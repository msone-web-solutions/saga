import { Link } from '@inertiajs/react';
import { Activity, Cpu, FolderGit2, ListChecks } from 'lucide-react';
import AppLogo from '@/components/app-logo';
import { MsoneSignatur } from '@/components/msone-signatur';
import { NavMain } from '@/components/nav-main';
import { NavUser } from '@/components/nav-user';
import {
    Sidebar,
    SidebarContent,
    SidebarFooter,
    SidebarHeader,
    SidebarMenu,
    SidebarMenuButton,
    SidebarMenuItem,
} from '@/components/ui/sidebar';
import { t } from '@/lib/i18n';
import { dashboard } from '@/routes';
import type { NavItem } from '@/types';

const mainNavItems = (): NavItem[] => [
    { title: t('nav.dashboard'), href: dashboard(), icon: Activity },
    { title: t('nav.repos'), href: '/repos', icon: FolderGit2 },
    { title: t('nav.pipelines'), href: '/runs', icon: ListChecks },
    { title: t('nav.runner'), href: '/runner', icon: Cpu },
];

export function AppSidebar() {
    return (
        <Sidebar collapsible="icon" variant="inset">
            <SidebarHeader>
                <SidebarMenu>
                    <SidebarMenuItem>
                        <SidebarMenuButton size="lg" asChild>
                            <Link href={dashboard()} prefetch>
                                <AppLogo />
                            </Link>
                        </SidebarMenuButton>
                    </SidebarMenuItem>
                </SidebarMenu>
            </SidebarHeader>

            <SidebarContent>
                <NavMain items={mainNavItems()} />
            </SidebarContent>

            <SidebarFooter className="gap-3">
                <NavUser />
                <MsoneSignatur />
            </SidebarFooter>
        </Sidebar>
    );
}
