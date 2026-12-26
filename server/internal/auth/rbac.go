package auth

import (
	"github.com/phonemanager/phonemanager-server/internal/model"
	"gorm.io/gorm"
)

// DataScope represents the effective device-group row-level visibility for an authenticated user.
type DataScope struct {
	All             bool
	AllowedGroupIDs []uint
}

// UserAccess aggregates a user's resolved RBAC roles, permission set, and group DataScope.
type UserAccess struct {
	User        model.SysUser
	Roles       []model.SysRole
	Permissions map[string]bool
	PermList    []string
	Scope       DataScope
}

// HasPerm checks whether the user possesses a specific RBAC permission code.
func (u *UserAccess) HasPerm(code string) bool {
	if u == nil {
		return false
	}
	if u.User.IsSuperAdmin {
		return true
	}
	return u.Permissions[code]
}

// CanAccessGroup checks whether a specific groupId falls inside the user's DataScope.
func (s DataScope) CanAccessGroup(groupID uint) bool {
	if s.All {
		return true
	}
	for _, g := range s.AllowedGroupIDs {
		if g == groupID {
			return true
		}
	}
	return false
}

// LoadUserAccess resolves a user's roles, permissions, and merged device-group DataScope from DB.
func LoadUserAccess(db *gorm.DB, userID uint) (*UserAccess, error) {
	var user model.SysUser
	if err := db.First(&user, userID).Error; err != nil {
		return nil, err
	}

	access := &UserAccess{
		User:        user,
		Permissions: make(map[string]bool),
	}

	var userRoles []model.SysUserRole
	db.Where("user_id = ?", userID).Find(&userRoles)

	roleIDs := make([]uint, 0, len(userRoles))
	for _, ur := range userRoles {
		roleIDs = append(roleIDs, ur.RoleID)
	}

	if len(roleIDs) > 0 {
		db.Where("id IN ? AND status = 1", roleIDs).Find(&access.Roles)
	}

	if user.IsSuperAdmin {
		access.Scope.All = true
		var allPerms []model.SysPermission
		db.Order("sort_order ASC").Find(&allPerms)
		for _, p := range allPerms {
			access.Permissions[p.Code] = true
			access.PermList = append(access.PermList, p.Code)
		}
		return access, nil
	}

	activeRoleIDs := make([]uint, 0, len(access.Roles))
	for _, r := range access.Roles {
		activeRoleIDs = append(activeRoleIDs, r.ID)
		if r.DataScope == "all" {
			access.Scope.All = true
		}
	}

	if len(activeRoleIDs) > 0 {
		var rps []model.SysRolePermission
		db.Where("role_id IN ?", activeRoleIDs).Find(&rps)
		for _, rp := range rps {
			if !access.Permissions[rp.PermissionCode] {
				access.Permissions[rp.PermissionCode] = true
				access.PermList = append(access.PermList, rp.PermissionCode)
			}
		}

		if !access.Scope.All {
			var rgs []model.SysRoleGroup
			db.Where("role_id IN ?", activeRoleIDs).Find(&rgs)
			seen := make(map[uint]bool)
			for _, rg := range rgs {
				if !seen[rg.GroupID] {
					seen[rg.GroupID] = true
					access.Scope.AllowedGroupIDs = append(access.Scope.AllowedGroupIDs, rg.GroupID)
				}
			}
		}
	}

	return access, nil
}

// ApplyDeviceScope restricts a GORM query on the devices table (or any table with a group_id column)
// according to the caller's DataScope.
func ApplyDeviceScope(query *gorm.DB, scope DataScope, column string) *gorm.DB {
	if scope.All {
		return query
	}
	if column == "" {
		column = "group_id"
	}
	if len(scope.AllowedGroupIDs) == 0 {
		return query.Where("1 = 0")
	}
	return query.Where(column+" IN ?", scope.AllowedGroupIDs)
}

// AllowedDeviceIDs returns all device IDs accessible under scope (nil, true means unrestricted).
func AllowedDeviceIDs(db *gorm.DB, scope DataScope) ([]uint, bool) {
	if scope.All {
		return nil, true
	}
	if len(scope.AllowedGroupIDs) == 0 {
		return []uint{}, false
	}
	var ids []uint
	db.Model(&model.Device{}).Where("group_id IN ?", scope.AllowedGroupIDs).Pluck("id", &ids)
	return ids, false
}

// CanAccessDevice verifies whether a single device is visible under scope.
func CanAccessDevice(db *gorm.DB, scope DataScope, deviceID uint) (*model.Device, bool) {
	var dev model.Device
	if err := db.First(&dev, deviceID).Error; err != nil {
		return nil, false
	}
	if !scope.CanAccessGroup(dev.GroupID) {
		return nil, false
	}
	return &dev, true
}
