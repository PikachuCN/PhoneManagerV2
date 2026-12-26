package auth_test

import (
	"path/filepath"
	"testing"

	"github.com/phonemanager/phonemanager-server/internal/auth"
	"github.com/phonemanager/phonemanager-server/internal/config"
	"github.com/phonemanager/phonemanager-server/internal/model"
	"github.com/phonemanager/phonemanager-server/internal/store"
)

func TestRBACAndGroupDataScopeIsolation(t *testing.T) {
	st, err := store.Open(config.DatabaseConfig{
		Driver: "sqlite",
		DSN:    filepath.Join(t.TempDir(), "rbac.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()
	if err := st.Seed(); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// Create 2 isolated device groups
	grpA := model.DeviceGroup{Code: "team_a", Name: "直播A组"}
	grpB := model.DeviceGroup{Code: "team_b", Name: "直播B组"}
	st.DB.Create(&grpA)
	st.DB.Create(&grpB)

	devA := model.Device{DeviceUUID: "uuid-a", Name: "Phone-A", GroupID: grpA.ID, Status: 1}
	devB := model.Device{DeviceUUID: "uuid-b", Name: "Phone-B", GroupID: grpB.ID, Status: 1}
	st.DB.Create(&devA)
	st.DB.Create(&devB)

	// Create custom role scoped ONLY to grpA with device:list permission
	roleA := model.SysRole{Code: "role_a", Name: "A组运维", DataScope: "custom_groups", Status: 1}
	st.DB.Create(&roleA)
	st.DB.Create(&model.SysRolePermission{RoleID: roleA.ID, PermissionCode: "device:list"})
	st.DB.Create(&model.SysRoleGroup{RoleID: roleA.ID, GroupID: grpA.ID})

	hash, _ := auth.HashPassword("pass123456")
	opUser := model.SysUser{Username: "op_a", PasswordHash: hash, Status: 1, IsSuperAdmin: false}
	st.DB.Create(&opUser)
	st.DB.Create(&model.SysUserRole{UserID: opUser.ID, RoleID: roleA.ID})

	// Verify operator access
	opAccess, err := auth.LoadUserAccess(st.DB, opUser.ID)
	if err != nil {
		t.Fatalf("LoadUserAccess op_a: %v", err)
	}
	if !opAccess.HasPerm("device:list") {
		t.Fatalf("expected op_a to have device:list")
	}
	if opAccess.HasPerm("ota:push") {
		t.Fatalf("expected op_a NOT to have ota:push")
	}
	if opAccess.Scope.All {
		t.Fatalf("expected op_a DataScope.All == false")
	}

	// ApplyDeviceScope must return ONLY devA
	var visible []model.Device
	auth.ApplyDeviceScope(st.DB.Model(&model.Device{}), opAccess.Scope, "group_id").Find(&visible)
	if len(visible) != 1 || visible[0].ID != devA.ID {
		t.Fatalf("expected only devA visible to op_a, got %+v", visible)
	}

	if _, ok := auth.CanAccessDevice(st.DB, opAccess.Scope, devA.ID); !ok {
		t.Fatalf("expected op_a can access devA")
	}
	if _, ok := auth.CanAccessDevice(st.DB, opAccess.Scope, devB.ID); ok {
		t.Fatalf("expected op_a CANNOT access devB")
	}

	// Verify superadmin sees both
	var admin model.SysUser
	st.DB.Where("username = ?", "admin").First(&admin)
	adminAccess, err := auth.LoadUserAccess(st.DB, admin.ID)
	if err != nil {
		t.Fatalf("LoadUserAccess admin: %v", err)
	}
	if !adminAccess.Scope.All || !adminAccess.HasPerm("ota:push") {
		t.Fatalf("expected superadmin unrestricted access")
	}
	var allVisible []model.Device
	auth.ApplyDeviceScope(st.DB.Model(&model.Device{}), adminAccess.Scope, "group_id").Find(&allVisible)
	if len(allVisible) != 2 {
		t.Fatalf("expected superadmin sees 2 devices, got %d", len(allVisible))
	}
}
