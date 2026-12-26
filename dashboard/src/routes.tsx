// The route table: every page, its navigation entry and whether it is a
// stats/log page that carries the node scope control (§10 principle 9).
// Pages are separate chunks (React.lazy) so the initial bundle holds only
// the shell; the dashboard's chart libraries load with the dashboard.
import { lazy, type ComponentType, type LazyExoticComponent } from 'react';
import {
  Activity,
  BookLock,
  Boxes,
  Gauge,
  Globe,
  History,
  KeyRound,
  Laptop,
  ListChecks,
  Monitor,
  MonitorSmartphone,
  Network,
  Plug,
  Router,
  Scale,
  ScrollText,
  Server,
  Settings,
  ShieldBan,
  ShieldCheck,
  ShieldX,
  Siren,
  Users,
  Wrench,
  type LucideIcon,
} from 'lucide-react';
import { Inbox } from 'lucide-react';
import { matchPath, newRedirect } from './lib/router';

export interface PageProps {
  params: Record<string, string>;
}

type Page = LazyExoticComponent<ComponentType<PageProps>> | ComponentType<PageProps>;

export interface RouteDef {
  path: string;
  /** Which navigation entry is highlighted (detail pages share their list's). */
  navKey: string;
  label: string;
  section: Section;
  icon: LucideIcon;
  page: Page;
  /** true: the toolbar shows the node selector; inline: the page owns it. */
  scoped?: boolean | 'inline';
  /** Not listed in the navigation (detail pages). */
  hidden?: boolean;
}

export const SECTIONS = ['Overview', 'Filtering', 'DNS', 'DHCP', 'System'] as const;
export type Section = (typeof SECTIONS)[number];

const Dashboard = lazy(() => import('./pages/DashboardPage'));
const QueryLog = lazy(() => import('./pages/QueryLogPage'));
const LongTerm = lazy(() => import('./pages/LongTermPage'));
const Lists = lazy(() => import('./pages/ListsPage'));
const ListDetail = lazy(() => import('./pages/ListDetailPage'));
const Domains = lazy(() => import('./pages/DomainsPage'));
const Allowlist = lazy(() => import('./pages/AllowlistPage'));
const Denylist = lazy(() => import('./pages/DenylistPage'));
const Groups = lazy(() => import('./pages/GroupsPage'));
const Clients = lazy(() => import('./pages/ClientsPage'));
const Devices = lazy(() => import('./pages/DevicesPage'));
const DeviceDetail = lazy(() => import('./pages/DeviceDetailPage'));
const DeviceActivate = lazy(() => import('./pages/DeviceActivatePage'));
const Policies = lazy(() => import('./pages/PoliciesPage'));
const PolicyDetail = lazy(() => import('./pages/PolicyDetailPage'));
const GroupDetail = lazy(() => import('./pages/GroupDetailPage'));
const ClientDetail = lazy(() => import('./pages/ClientDetailPage'));
const Inventory = lazy(() => import('./pages/InventoryPage'));
const Zones = lazy(() => import('./pages/ZonesPage'));
const ZoneDetail = lazy(() => import('./pages/ZoneDetailPage'));
const Upstreams = lazy(() => import('./pages/UpstreamsPage'));
const UpstreamGroup = lazy(() => import('./pages/UpstreamGroupPage'));
const Nodes = lazy(() => import('./pages/NodesPage'));
const DHCP = lazy(() => import('./pages/DHCPPage'));
const DHCPScope = lazy(() => import('./pages/DHCPScopePage'));
const DHCPLeases = lazy(() => import('./pages/DHCPLeasesPage'));
const SettingsPage = lazy(() => import('./pages/SettingsPage'));
const Tools = lazy(() => import('./pages/ToolsPage'));
const MigrationRun = lazy(() => import('./pages/MigrationRunPage'));
const Messages = lazy(() => import('./pages/MessagesPage'));
const Access = lazy(() => import('./pages/AccessPage'));
const Audit = lazy(() => import('./pages/AuditPage'));
const License = lazy(() => import('./pages/LicensePage'));
const Integrations = lazy(() => import('./pages/IntegrationsPage'));
const IntegrationDetail = lazy(() => import('./pages/IntegrationDetailPage'));
const Requests = lazy(() => import('./pages/RequestsPage'));
const RequestDetail = lazy(() => import('./pages/RequestDetailPage'));

export const ROUTES: RouteDef[] = [
  { path: '/', navKey: 'dashboard', label: 'Dashboard', section: 'Overview', icon: Gauge, page: Dashboard, scoped: true },
  { path: '/queries', navKey: 'queries', label: 'Query log', section: 'Overview', icon: Activity, page: QueryLog, scoped: 'inline' },
  { path: '/history', navKey: 'history', label: 'Long-term', section: 'Overview', icon: History, page: LongTerm, scoped: 'inline' },
  { path: '/lists', navKey: 'lists', label: 'Lists', section: 'Filtering', icon: ListChecks, page: Lists },
  { path: '/lists/new', navKey: 'lists', label: 'New list', section: 'Filtering', icon: ListChecks, page: newRedirect('/lists'), hidden: true },
  { path: '/lists/:ns/:name', navKey: 'lists', label: 'List', section: 'Filtering', icon: ListChecks, page: ListDetail, hidden: true },
  { path: '/domains', navKey: 'domains', label: 'Domains', section: 'Filtering', icon: ShieldBan, page: Domains },
  { path: '/allowlist', navKey: 'allowlist', label: 'Allowlist', section: 'Filtering', icon: ShieldCheck, page: Allowlist },
  { path: '/denylist', navKey: 'denylist', label: 'Denylist', section: 'Filtering', icon: ShieldX, page: Denylist },
  { path: '/groups', navKey: 'groups', label: 'Groups', section: 'Filtering', icon: Users, page: Groups },
  { path: '/groups/new', navKey: 'groups', label: 'New group', section: 'Filtering', icon: Users, page: newRedirect('/groups'), hidden: true },
  { path: '/groups/:ns/:name', navKey: 'groups', label: 'Group', section: 'Filtering', icon: Users, page: GroupDetail, hidden: true },
  { path: '/clients', navKey: 'clients', label: 'Clients', section: 'Filtering', icon: Monitor, page: Clients, scoped: true },
  { path: '/inventory', navKey: 'inventory', label: 'Inventory', section: 'Filtering', icon: Boxes, page: Inventory },
  { path: '/clients/:key', navKey: 'clients', label: 'Client', section: 'Filtering', icon: Monitor, page: ClientDetail, scoped: true, hidden: true },
  { path: '/devices', navKey: 'devices', label: 'Devices', section: 'Filtering', icon: Laptop, page: Devices },
  { path: '/devices/activate', navKey: 'devices', label: 'Add this computer', section: 'Filtering', icon: Laptop, page: DeviceActivate, hidden: true },
  { path: '/devices/:id', navKey: 'devices', label: 'Device', section: 'Filtering', icon: Laptop, page: DeviceDetail, hidden: true },
  { path: '/policies', navKey: 'policies', label: 'Policies', section: 'Filtering', icon: Scale, page: Policies },
  { path: '/policies/new', navKey: 'policies', label: 'New policy', section: 'Filtering', icon: Scale, page: newRedirect('/policies'), hidden: true },
  { path: '/policies/:ns/:name', navKey: 'policies', label: 'Policy', section: 'Filtering', icon: Scale, page: PolicyDetail, hidden: true },
  { path: '/zones', navKey: 'zones', label: 'Zones', section: 'DNS', icon: Globe, page: Zones },
  { path: '/zones/new', navKey: 'zones', label: 'New zone', section: 'DNS', icon: Globe, page: newRedirect('/zones'), hidden: true },
  { path: '/zones/:zone', navKey: 'zones', label: 'Zone', section: 'DNS', icon: Globe, page: ZoneDetail, hidden: true },
  { path: '/upstreams', navKey: 'upstreams', label: 'Upstreams', section: 'DNS', icon: Network, page: Upstreams },
  { path: '/upstreams/new', navKey: 'upstreams', label: 'New upstream group', section: 'DNS', icon: Network, page: newRedirect('/upstreams'), hidden: true },
  { path: '/upstreams/:group', navKey: 'upstreams', label: 'Upstream group', section: 'DNS', icon: Network, page: UpstreamGroup, hidden: true },
  { path: '/dhcp', navKey: 'dhcp', label: 'Scopes', section: 'DHCP', icon: Router, page: DHCP },
  { path: '/dhcp/:scope', navKey: 'dhcp', label: 'DHCP scope', section: 'DHCP', icon: Router, page: DHCPScope, hidden: true },
  { path: '/leases', navKey: 'leases', label: 'Leases', section: 'DHCP', icon: MonitorSmartphone, page: DHCPLeases },
  { path: '/nodes', navKey: 'nodes', label: 'Nodes', section: 'System', icon: Server, page: Nodes },
  { path: '/integrations', navKey: 'integrations', label: 'Integrations', section: 'System', icon: Plug, page: Integrations },
  { path: '/integrations/:ns/:name', navKey: 'integrations', label: 'Integration', section: 'System', icon: Plug, page: IntegrationDetail, hidden: true },
  { path: '/settings', navKey: 'settings', label: 'Settings', section: 'System', icon: Settings, page: SettingsPage },
  { path: '/tools', navKey: 'tools', label: 'Tools', section: 'System', icon: Wrench, page: Tools },
  { path: '/tools/migrations/:id', navKey: 'tools', label: 'Migration run', section: 'System', icon: Wrench, page: MigrationRun, hidden: true },
  { path: '/messages', navKey: 'messages', label: 'Diagnosis', section: 'System', icon: Siren, page: Messages },
  { path: '/license', navKey: 'license', label: 'License', section: 'System', icon: KeyRound, page: License },
  { path: '/access', navKey: 'access', label: 'Access', section: 'System', icon: BookLock, page: Access },
  { path: '/audit', navKey: 'audit', label: 'Audit Log', section: 'System', icon: ScrollText, page: Audit },
  { path: '/requests', navKey: 'requests', label: 'Requests', section: 'Filtering', icon: Inbox, page: Requests },
  { path: '/requests/:ns/:name', navKey: 'requests', label: 'Request', section: 'Filtering', icon: Inbox, page: RequestDetail, hidden: true },
];

/** Icons reused by pages for the same concepts. */
export const ICONS = { log: ScrollText };

/** The route a path resolves to, with its parameters. */
export function resolveRoute(path: string): { route: RouteDef; params: Record<string, string> } | null {
  for (const route of ROUTES) {
    const params = matchPath(route.path, path);
    if (params) return { route, params };
  }
  return null;
}
