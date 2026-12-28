export default function access(initialState: { currentUser?: API.CurrentUser } | undefined) {
  const user = initialState?.currentUser;
  const perms = new Set(user?.permissions ?? []);
  const roleCodes = (user?.roles ?? []).map((r: any) => (typeof r === 'string' ? r : r?.code));
  const isSuperAdmin =
    Boolean(user?.isSuperAdmin) ||
    roleCodes.includes('superadmin') ||
    roleCodes.includes('admin') ||
    perms.has('*');

  const can = (code: string): boolean => {
    if (!user) return false;
    if (isSuperAdmin) return true;
    return perms.has(code);
  };

  const canAny = (...codes: string[]): boolean => {
    if (!user) return false;
    if (isSuperAdmin) return true;
    return codes.some((c) => perms.has(c));
  };

  return {
    isSuperAdmin,
    can,
    canAny,
    canViewDevice: canAny('device:list', 'device:edit', 'device:command'),
    canEditDevice: can('device:edit'),
    canDeleteDevice: can('device:delete'),
    canRemoteControl: canAny('device:webadb:remote', 'device:accessibility:control'),
    canProvision: canAny('device:usb:provision', 'device:edit'),
    canViewProxy: canAny('proxy:view', 'proxy:manage'),
    canManageProxy: can('proxy:manage'),
    canViewOta: canAny('ota:view', 'ota:push'),
    canPushOta: can('ota:push'),
    canManageConfig: canAny('config:manage', 'backup:manage', 'device:edit'),
    canManageMcms: can('mcms:manage'),
    canManageOpenApi: can('openapi:manage'),
    canManageSystemSettings: can('system:settings'),
    canManageUser: can('user:manage'),
    canManageRole: can('role:manage'),
    canManageAlert: can('alert:manage'),
    canManageBackup: can('backup:manage'),
    canViewAudit: can('audit:view'),
    canViewServer: can('server:view'),
  };
}
