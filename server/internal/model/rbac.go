package model

import "time"

// SysUser represents an administrator or operator account.
type SysUser struct {
	ID           uint       `gorm:"primaryKey" json:"id"`
	Username     string     `gorm:"size:64;uniqueIndex;not null" json:"username"`
	PasswordHash string     `gorm:"size:255;not null" json:"-"`
	DisplayName  string     `gorm:"size:100" json:"displayName"`
	Email        string     `gorm:"size:128" json:"email"`
	Phone        string     `gorm:"size:32" json:"phone"`
	Status       int        `gorm:"default:1;index" json:"status"` // 1=active, 0=disabled
	IsSuperAdmin bool       `gorm:"default:false" json:"isSuperAdmin"`
	LastLoginAt  *time.Time `json:"lastLoginAt"`
	LastLoginIP  string     `gorm:"size:64" json:"lastLoginIp"`
	Remark       string     `gorm:"size:500" json:"remark"`
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`

	// Computed fields populated on read
	RoleIDs            []uint    `gorm:"-" json:"roleIds,omitempty"`
	Roles              []SysRole `gorm:"-" json:"roles,omitempty"`
	Permissions        []string  `gorm:"-" json:"permissions,omitempty"`
	DataScope          string    `gorm:"-" json:"dataScope,omitempty"`
	GroupIDs           []uint    `gorm:"-" json:"groupIds,omitempty"`
	MustChangePassword bool      `gorm:"-" json:"mustChangePassword"`
}

// SysRole defines an enterprise RBAC role with group-level data scope.
type SysRole struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	Code        string    `gorm:"size:64;uniqueIndex;not null" json:"code"`
	Name        string    `gorm:"size:100;not null" json:"name"`
	Description string    `gorm:"size:500" json:"description"`
	DataScope   string    `gorm:"size:32;default:'all';not null" json:"dataScope"` // all | custom_groups
	IsSystem    bool      `gorm:"default:false" json:"isSystem"`
	Status      int       `gorm:"default:1" json:"status"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`

	// Computed fields
	PermissionCodes []string `gorm:"-" json:"permissionCodes,omitempty"`
	GroupIDs        []uint   `gorm:"-" json:"groupIds,omitempty"`
}

// SysUserRole maps users to roles.
type SysUserRole struct {
	UserID uint `gorm:"primaryKey" json:"userId"`
	RoleID uint `gorm:"primaryKey" json:"roleId"`
}

// SysPermission catalogs menu/button/API permissions.
type SysPermission struct {
	ID          uint   `gorm:"primaryKey" json:"id"`
	Code        string `gorm:"size:100;uniqueIndex;not null" json:"code"`
	Name        string `gorm:"size:100;not null" json:"name"`
	Module      string `gorm:"size:64;index" json:"module"`
	Type        string `gorm:"size:32;default:'api'" json:"type"` // menu | button | api
	ParentCode  string `gorm:"size:100" json:"parentCode"`
	SortOrder   int    `gorm:"default:0" json:"sortOrder"`
	Description string `gorm:"size:255" json:"description"`
}

// SysRolePermission maps roles to permission codes.
type SysRolePermission struct {
	RoleID         uint   `gorm:"primaryKey" json:"roleId"`
	PermissionCode string `gorm:"primaryKey;size:100" json:"permissionCode"`
}

// SysRoleGroup grants device-group data scope access to a role when DataScope == "custom_groups".
type SysRoleGroup struct {
	RoleID  uint `gorm:"primaryKey" json:"roleId"`
	GroupID uint `gorm:"primaryKey" json:"groupId"`
}

// SysPasskey stores WebAuthn credentials bound to a user.
type SysPasskey struct {
	ID             uint       `gorm:"primaryKey" json:"id"`
	UserID         uint       `gorm:"index;not null" json:"userId"`
	Name           string     `gorm:"size:128;not null" json:"name"`
	CredentialID   string     `gorm:"size:255;uniqueIndex;not null" json:"credentialId"`
	CredentialJSON string     `gorm:"type:text;not null" json:"-"`
	SignCount      uint32     `gorm:"default:0" json:"signCount"`
	LastUsedAt     *time.Time `json:"lastUsedAt"`
	CreatedAt      time.Time  `json:"createdAt"`
}

// SysAuditLog records security-sensitive management operations.
type SysAuditLog struct {
	ID         int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	UserID     uint      `gorm:"index" json:"userId"`
	Username   string    `gorm:"size:64;index" json:"username"`
	Action     string    `gorm:"size:128;index" json:"action"`
	Resource   string    `gorm:"size:64;index" json:"resource"`
	ResourceID string    `gorm:"size:64" json:"resourceId"`
	Method     string    `gorm:"size:16" json:"method"`
	Path       string    `gorm:"size:255" json:"path"`
	StatusCode int       `json:"statusCode"`
	ClientIP   string    `gorm:"size:64" json:"clientIp"`
	Detail     string    `gorm:"type:text" json:"detail"`
	DurationMs int64     `json:"durationMs"`
	CreatedAt  time.Time `gorm:"index" json:"createdAt"`
}

// SystemSetting stores runtime key-value settings (MCMS config, GitHub repo, AMap key, etc.).
type SystemSetting struct {
	Key         string    `gorm:"primaryKey;size:128" json:"key"`
	Value       string    `gorm:"type:text" json:"value"`
	Description string    `gorm:"size:255" json:"description"`
	UpdatedAt   time.Time `json:"updatedAt"`
}
