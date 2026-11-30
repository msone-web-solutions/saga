import '@/css/app.css';
import type { ComponentType, ReactNode } from 'react';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { Toaster } from '@/components/ui/sonner';
import { TooltipProvider } from '@/components/ui/tooltip';
import { initializeTheme } from '@/hooks/use-appearance';
import AppLayout from '@/layouts/app-layout';
import { json, q, text } from '@/lib/api';
import { useLang } from '@/lib/i18n';
import type { Props, Route } from '@/lib/inertia';
import { NichtGefunden, starten, teileSetzen, usePage } from '@/lib/inertia';
import Anmelden from '@/pages/anmelden';
import Einrichten from '@/pages/einrichten';
import Konto from '@/pages/konto';
import NichtGefundenSeite from '@/pages/nicht-gefunden';
import CommitPage from '@/pages/saga/commit';
import JobPage from '@/pages/saga/job';
import Code from '@/pages/saga/code';
import Leitstand from '@/pages/saga/leitstand';
import MRSeite from '@/pages/saga/mr';
import MRs from '@/pages/saga/mrs';
import RunnerSeite from '@/pages/saga/runner';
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
    { muster: /^\/login$/, component: 'login', seite: seite(Anmelden), layout: null, oeffentlich: true, lader: async () => ({}) },
    { muster: /^\/setup$/, component: 'setup', seite: seite(Einrichten), layout: null, oeffentlich: true, lader: async () => ({}) },
    { muster: /^\/account$/, component: 'account', seite: seite(Konto), layout: AppLayout, lader: async () => ({ passkeys: await json('/auth/passkeys'), ssh: await json('/auth/ssh') }) },
    {
        muster: /^\/(?:dashboard)?$/,
        component: 'saga/leitstand',
        seite: seite(Leitstand),
        layout: AppLayout,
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
                json(`/api/repos/${q(name)}/environments`),
                json(`/api/repos/${q(name)}/schedules`),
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
    {
        muster: /^\/repos\/([A-Za-z0-9][A-Za-z0-9._-]*)\/mrs$/,
        component: 'saga/mrs',
        seite: seite(MRs),
        layout: AppLayout,
        lader: async ({ params: [name] }) => {
            const [repos, mrs, einstellung] = await Promise.all([json<Repo[]>('/api/repos'), json(`/api/repos/${q(name)}/mrs`), json(`/api/repos/${q(name)}/settings`)]);
            const repo = repos.find((r) => r.name === name);
            if (!repo) throw new NichtGefunden();
            return { repo, mrs, einstellung };
        },
    },
    {
        muster: /^\/repos\/([A-Za-z0-9][A-Za-z0-9._-]*)\/mrs\/([0-9]+)$/,
        component: 'saga/mr',
        seite: seite(MRSeite),
        layout: AppLayout,
        lader: async ({ params: [repo, nr] }) => ({ repo, ansicht: await json(`/api/repos/${q(repo)}/mrs/${nr}`) }),
    },
    {
        muster: /^\/repos\/([A-Za-z0-9][A-Za-z0-9._-]*)\/code$/,
        component: 'saga/code',
        seite: seite(Code),
        layout: AppLayout,
        lader: async ({ params: [name], query }) => {
            const repos = await json<Repo[]>('/api/repos');
            const repo = repos.find((r) => r.name === name);
            if (!repo) throw new NichtGefunden();
            const refName = query.get('ref') || (repo.branches.some((b) => b.name === 'main') ? 'main' : (repo.branches[0]?.name ?? 'main'));
            const pfad = query.get('path') ?? query.get('pfad') ?? '';
            const qs = `ref=${q(refName)}&path=${q(pfad)}`;
            let baum = null;
            let datei = null;
            try {
                baum = ((await json<{ entries: unknown[] }>(`/api/repos/${q(name)}/tree?${qs}`)).entries);
            } catch {
                datei = await json(`/api/repos/${q(name)}/file?${qs}`);
            }
            const historie = await json(`/api/repos/${q(name)}/history?${qs}`);
            return { repo, refName, pfad, baum, datei, historie };
        },
    },
    { muster: /^\/runner$/, component: 'saga/runner', seite: seite(RunnerSeite), layout: AppLayout, lader: async () => ({ state: await json('/api/state') }) },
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
    useLang(); // beim Umschalten der Sprache alles neu zeichnen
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
        const r = await fetch('/auth/me', { credentials: 'same-origin' });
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
