import { defineConfig } from '@umijs/max';

export default defineConfig({
  title: 'PhoneManager v2',
  antd: {
    configProvider: {},
  },
  access: {},
  model: {},
  initialState: {},
  request: {},
  mock: false,
  hash: true,
  esbuildMinifyIIFE: true,
  outputPath: 'dist',
  layout: {
    title: 'PhoneManager v2',
    locale: false,
  },
  proxy: {
    '/api': {
      target: 'http://127.0.0.1:5000',
      changeOrigin: true,
      ws: true,
    },
  },
  routes: [
    {
      path: '/login',
      layout: false,
      component: './Login',
    },
    { path: '/', redirect: '/dashboard' },

    // ===== 运营总览 =====
    {
      name: '运营大盘',
      path: '/dashboard',
      icon: 'DashboardOutlined',
      component: './Dashboard',
    },

    // ===== 设备中心 =====
    {
      name: '设备中心',
      path: '/devices',
      icon: 'MobileOutlined',
      routes: [
        {
          name: '设备列表',
          path: '/devices',
          component: './Device/List',
          access: 'canViewDevice',
        },
        {
          name: '设备详情',
          path: '/devices/:id',
          component: './Device/Detail',
          hideInMenu: true,
          access: 'canViewDevice',
        },
        {
          name: '远程控制台',
          path: '/devices/:id/remote',
          component: './Device/RemoteConsole',
          hideInMenu: true,
          access: 'canRemoteControl',
        },
        {
          name: '新机配机中心',
          path: '/devices/provision',
          component: './Device/Provision',
          access: 'canProvision',
        },
        {
          name: '设备地图',
          path: '/devices/map',
          component: './Device/Map',
          access: 'canViewDevice',
        },
        {
          name: '设备分组',
          path: '/devices/groups',
          component: './Device/Groups',
          access: 'canEditDevice',
        },
      ],
    },

    // ===== 4G SOCKS5 代理中转 =====
    {
      name: '代理中转站',
      path: '/proxy',
      icon: 'GlobalOutlined',
      routes: [
        {
          name: '路由与专属端口',
          path: '/proxy/endpoints',
          component: './Proxy/Endpoints',
          access: 'canViewProxy',
        },
        {
          name: '代理访问账号',
          path: '/proxy/accounts',
          component: './Proxy/Accounts',
          access: 'canManageProxy',
        },
      ],
    },

    // ===== OTA 与远程配置 =====
    {
      name: '客户端与升级',
      path: '/ota',
      icon: 'CloudUploadOutlined',
      routes: [
        {
          name: 'OTA 版本中心',
          path: '/ota/releases',
          component: './Ota/Releases',
          access: 'canViewOta',
        },
        {
          name: '远程配置下发',
          path: '/ota/config',
          component: './Ota/RemoteConfig',
          access: 'canManageConfig',
        },
        {
          name: '远程壁纸下发',
          path: '/ota/wallpapers',
          component: './Ota/Wallpapers',
          access: 'canManageConfig',
        },
      ],
    },

    // ===== 资产协同与开放平台 =====
    {
      name: '生态与集成',
      path: '/integration',
      icon: 'ApiOutlined',
      routes: [
        {
          name: 'MCMS V5 资产同步',
          path: '/integration/mcms',
          component: './Integration/Mcms',
          access: 'canManageMcms',
        },
        {
          name: 'OpenAPI 开放密钥',
          path: '/integration/openapi',
          component: './Integration/OpenApi',
          access: 'canManageOpenApi',
        },
      ],
    },

    // ===== 系统与安全管理 =====
    {
      name: '系统管理',
      path: '/system',
      icon: 'SettingOutlined',
      routes: [
        {
          name: '用户管理',
          path: '/system/users',
          component: './System/Users',
          access: 'canManageUser',
        },
        {
          name: '角色与数据权限',
          path: '/system/roles',
          component: './System/Roles',
          access: 'canManageRole',
        },
        {
          name: '告警规则与历史',
          path: '/system/alerts',
          component: './System/Alerts',
          access: 'canManageAlert',
        },
        {
          name: '机型市场名映射',
          path: '/system/market-names',
          component: './System/MarketNames',
          access: 'canManageConfig',
        },
        {
          name: '数据备份与清理',
          path: '/system/backup',
          component: './System/Backup',
          access: 'canManageBackup',
        },
        {
          name: '操作审计日志',
          path: '/system/audit-logs',
          component: './System/AuditLogs',
          access: 'canViewAudit',
        },
        {
          name: '服务端运行态',
          path: '/system/server',
          component: './System/Server',
          access: 'canViewServer',
        },
      ],
    },

    { path: '*', layout: false, component: './404' },
  ],
  npmClient: 'npm',
});
