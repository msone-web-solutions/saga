import '@/css/app.css';
import type { ComponentType, ReactNode } from 'react';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { Toaster } from '@/components/ui/sonner';
import { TooltipProvider } from '@/components/ui/tooltip';
import { initializeTheme } from '@/hooks/use-appearance';
import AppLayout from '@/layouts/app-layout';
import { json, q, text } from '@/lib/api';
import type { Props, Route } from '@/lib/inertia';
import { NichtGefunden, starten, teileSetzen, usePage } from '@/lib/inertia';
import Anmelden from '@/pages/anmelden';
import Einrichten from '@/pages/einrichten';
import Konto from '@/pages/konto';
import NichtGefundenSeite from '@/pages/nicht-gefunden';
import CommitPage from '@/pages/saga/commit';
import JobPage from '@/pages/saga/job';
import Leitstand from '@/pages/saga/leitstand';
import RepoPage from '@/pages/saga/repo';
import Repos from '@/pages/saga/repos';
import Runs from '@/pages/saga/runs';
import type { Repo, SagaState } from '@/types/saga';

const minuten = (q: URLSearchParams) => {
    const m = Number(q.get('minutes'));

    return [15, 60, 240, 1440].includes(m) ? m : 60;
};

const seite = <T,>(c: ComponentType<T>) => c as unknown as ComponentType<Props>;

const routen: Route[] = [
    { muster: /^\/anmelden$/, component: 'anmelden', seite: seite(Anmelden), layout: null, oeffentlich: true, lader: async () => ({}) },
    { muster: /^\/einrichten$/, component: 'einrichten', seite: seite(Einrichten), layout: null, oeffentlich: true, lader: async () => ({}) },
    { muster: /^\/konto$/, component: 'konto', seite: seite(Konto), layout: AppLayout, lader: async () => ({ passkeys: await json('/auth/passkeys') }) },
    {
        muster: /^\/(?:dashboard)?$/,
        component: 'saga/leitstand',
        seite: seite(Leitstand),
        layout: null,
        lader: async ({ query }) => ({ metrics: await json(`/api/metrics?minutes=${minuten(query)}`) }),
    },
    { muster: /^\/repos$/, component: 'saga/repos', seite: seite(Repos), layout: AppLayout, lader: async () => ({ repos: await json('/api/repos') }) },
    {
        muster: /^\/repos\/([A-Za-z0-9][A-Za-z0-9._-]*)$/,
        component: 'saga/repo',
        seite: seite(RepoPage),
        layout: AppLayout,
        lader: async ({ params: [name], query }) => {
            const repos = await json<Repo[]>('/api/repos');
            const repo = repos.find((r) => r.name === name);
            if (!repo) {
                throw new NichtGefunden();
            }
            const branches = repo.branches.map((b) => b.name);
            let ref = query.get('ref') ?? '';
            if (!branches.includes(ref)) {
                ref = branches[0] ?? '';
            }
            const [commits, umgebungen, zeitplaene] = await Promise.all([
                ref === '' ? [] : json(`/api/repos/${q(name)}/commits?ref=${q(ref)}`),
                json(`/api/repos/${q(name)}/umgebungen`),
                json(`/api/repos/${q(name)}/zeitplaene`),
            ]);

            return { repo, ref, commits, umgebungen, zeitplaene };
        },
    },
    {
        muster: /^\/repos\/([A-Za-z0-9][A-Za-z0-9._-]*)\/commits\/([0-9a-f]{7,40})$/,
        component: 'saga/commit',
        seite: seite(CommitPage),
        layout: AppLayout,
        lader: async ({ params: [repo, sha] }) => {
            const [diff, state] = await Promise.all([text(`/api/repos/${q(repo)}/commits/${sha}`), json<SagaState>('/api/state')]);
            const voll = /^commit ([0-9a-f]{40})/.exec(diff)?.[1] ?? sha;
            const pipeline = (state.pipelines ?? []).find((p) => p.repo === repo && p.sha === voll) ?? null;

            return { repo, sha: voll, diff, pipeline };
        },
    },
    { muster: /^\/runs$/, component: 'saga/runs', seite: seite(Runs), layout: AppLayout, lader: async () => ({ state: await json('/api/state') }) },
    {
        muster: /^\/jobs\/(j[0-9]+)$/,
        component: 'saga/job',
        seite: seite(JobPage),
        layout: AppLayout,
        lader: async ({ params: [id] }) => {
            const [j, log] = await Promise.all([json<Props>(`/api/jobs/${id}`), text(`/api/jobs/${id}/log`)]);

            return { ...j, log };
        },
    },
];

function App() {
    const page = usePage();
    if (page.component === 'nicht-gefunden') {
        return <NichtGefundenSeite />;
    }
    const r = routen.find((x) => x.component === page.component);
    if (!r) {
        return null; // erster Ladevorgang
    }
    const Seite = r.seite;
    const Layout = (r.layout ?? null) as ComponentType<{ children: ReactNode }> | null;
    const inhalt = <Seite key={page.component} {...page.props} />;

    return Layout ? <Layout>{inhalt}</Layout> : inhalt;
}

initializeTheme();

async function los() {
    try {
        const r = await fetch('/auth/ich', { credentials: 'same-origin' });
        if (r.ok) {
            const d = (await r.json()) as { user: Props; csrf: string };
            teileSetzen({ auth: { user: d.user as never }, csrf: d.csrf });
        }
    } catch {
        // Saga nicht erreichbar: Seiten zeigen ihren Zustand
    }
    teileSetzen({ sidebarOpen: !document.cookie.includes('sidebar_state=false') });
    starten(routen);
    createRoot(document.getElementById('app')!).render(
        <StrictMode>
            <TooltipProvider delayDuration={0}>
                <App />
                <Toaster />
            </TooltipProvider>
        </StrictMode>,
    );
}

void los();
