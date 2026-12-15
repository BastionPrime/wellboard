import {
  createRouter,
  createWebHashHistory,
  type RouteRecordRaw,
} from 'vue-router'
import { useManager } from './stores/manager'
const inventory = () => import('./views/infrastructure/Inventory.vue')
const monitor = () => import('./views/monitor/Monitor.vue')
const admin = () => import('./views/admin/Admin.vue')
const config = () => import('./features/routes/EditorView.vue')
export const sections = [
  ['Обзор', 'Overview'],
  ['Инфраструктура', 'Infrastructure'],
  ['Конфигурации', 'Configuration'],
  ['Пользователи VPN', 'VPN users'],
  ['Мониторинг', 'Monitoring'],
  ['Администрирование', 'Administration'],
]
export const pages: [
  string,
  string,
  string,
  number,
  () => Promise<unknown>,
  string?,
][] = [
  [
    'overview',
    'Обзор',
    'Overview',
    0,
    () => import('./views/overview/Home.vue'),
    'status',
  ],
  ['subscriptions', 'Подписки', 'Subscriptions', 1, inventory],
  ['servers', 'Серверы', 'Servers', 1, inventory],
  ['server-groups', 'Группы серверов', 'Server groups', 1, inventory],
  ['network', 'Сеть', 'Network', 1, inventory],
  ['devices', 'Устройства LAN', 'LAN devices', 1, inventory],
  ['device-groups', 'Группы устройств', 'Device groups', 1, inventory],
  ['routes/table', 'Маршруты', 'Routes', 2, config],
  ['routes/graph', 'Граф', 'Graph', 2, config],
  ['services', 'Сервисы', 'Services', 2, config],
  ['lists', 'Свои списки', 'Lists', 2, config],
  ['geo', 'GeoIP и источники', 'GeoIP and sources', 2, config],
  ['changes', 'Изменения', 'Changes', 2, config],
  [
    'vpn-users',
    'Remnawave',
    'Remnawave',
    3,
    () => import('./views/users/Users.vue'),
  ],
  ['connections', 'Соединения', 'Connections', 4, monitor, 'connections.list'],
  ['diagnostics', 'Маршрут', 'Route analysis', 4, monitor, 'routes.explain'],
  ['checks', 'Проверки', 'Checks', 4, monitor, 'diagnostics.run'],
  ['logs', 'Журнал', 'Logs', 4, monitor, 'status'],
  ['settings', 'Настройки', 'Settings', 5, admin, 'session'],
  ['profiles', 'Профили', 'Profiles', 5, admin],
  ['backup', 'Данные', 'Backup', 5, admin],
  ['system', 'Состояние системы', 'System', 5, admin, 'status'],
]
export const routes: RouteRecordRaw[] = [
  { path: '/', redirect: '/overview' },
  ...pages.map(
    ([name, , , section, component, grant = 'config.get']) =>
      ({
        path: `/${name}/:id([A-Za-z0-9][A-Za-z0-9_.-]{0,63})?`,
        name,
        component,
        meta: { section, grant },
        props: component === config ? () => ({ profile: useManager().profile }) : false,
      }) as RouteRecordRaw,
  ),
  ...Object.entries({
    dashboard: 'overview',
    sources: 'subscriptions',
    groups: 'server-groups',
    routes: 'routes/table',
    templates: 'services',
    monitoring: 'connections',
    wizard: 'subscriptions',
    login: 'overview',
  }).map(([path, target]) => ({ path: '/' + path, redirect: '/' + target })),
  {
    path: '/:pathMatch(.*)*',
    name: 'missing',
    component: { render: () => null },
  },
]
export const router = createRouter({
  history: createWebHashHistory(),
  routes,
  scrollBehavior: (_to, _from, saved) => saved || { top: 0 },
})
router.beforeEach(async (to) => {
  const m = useManager()
  if (!m.ready) await m.connect()
  if (to.hash || Object.keys(to.query).length)
    return { path: to.path, replace: true }
})
