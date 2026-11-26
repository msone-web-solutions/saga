import { Link, router } from '@inertiajs/react';
import { senden } from '@/lib/api';
import { CircleAlert } from 'lucide-react';
import type { ReactNode } from 'react';
import { clock, commitUrl, jobUrl, ms, repoUrl, short, statusClass, statusLabel } from '@/lib/saga';
import { cn } from '@/lib/utils';
import type { Job, Run } from '@/types/saga';

export function StatusBadge({ status }: { status: string }) {
    return (
        <span
            className={cn(
                'inline-flex items-center rounded-full border border-current px-2 py-0.5 text-xs whitespace-nowrap',
                statusClass[status] ?? statusClass.none,
            )}
        >
            {status === 'running' && <span className="mr-1.5 size-1.5 animate-pulse rounded-full bg-current" />}
            {statusLabel[status] ?? status}
        </span>
    );
}

export function LiveDot({ live }: { live: boolean }) {
    return (
        <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
            <span className={cn('size-2 rounded-full', live ? 'animate-pulse bg-emerald-500' : 'bg-amber-500')} />
            {live ? 'live' : 'fragt alle 3 s nach'}
        </span>
    );
}

export function JobChip({ job }: { job: Job }) {
    return (
        <Link
            href={jobUrl(job.id)}
            className="inline-flex items-center gap-1.5 rounded-md border px-2 py-1 text-xs hover:border-sky-500"
        >
            <span className={cn('text-[10px]', statusClass[job.status])}>●</span>
            <span className="font-medium">{job.name}</span>
            {job.umgebung && <span className="text-muted-foreground">⇢ {job.umgebung}</span>}
            {job.uebernommen && <span className="text-muted-foreground">übernommen</span>}
            <span className="text-muted-foreground tabular-nums">
                {job.sandbox ? `${job.sandbox} · ` : ''}
                {job.started ? `Start ${ms(job.start_ms)}` : statusLabel[job.status]}
                {job.started && job.finished ? ` · ${ms(job.duration_ms)}` : ''}
            </span>
        </Link>
    );
}

/** Jobs eines Laufs, nach Stufen gruppiert; wiederholte Jobs zeigen nur die neueste Fassung. */
export function JobListe({ jobs }: { jobs?: Job[] }) {
    const aktiv = (jobs ?? []).filter((j) => !j.ersetzt_durch);
    if (aktiv.length === 0) {
        return null;
    }
    const stufen: { name: string; jobs: Job[] }[] = [];
    for (const j of aktiv) {
        const name = j.stage ?? '';
        const letzte = stufen[stufen.length - 1];
        if (letzte && letzte.name === name) {
            letzte.jobs.push(j);
        } else {
            stufen.push({ name, jobs: [j] });
        }
    }
    return (
        <div className="mt-2 flex flex-wrap items-center gap-1.5">
            {stufen.map((st, i) => (
                <div key={`${st.name}-${i}`} className="flex flex-wrap items-center gap-1.5">
                    {i > 0 && <span className="text-xs text-muted-foreground">→</span>}
                    {stufen.length > 1 && st.name && <span className="text-[10px] text-muted-foreground">{st.name}</span>}
                    {st.jobs.map((j) => (
                        <JobChip key={j.id} job={j} />
                    ))}
                </div>
            ))}
        </div>
    );
}

export function Hinweise({ hinweise }: { hinweise?: string[] }) {
    if (!hinweise || hinweise.length === 0) {
        return null;
    }
    return (
        <details className="mt-2 text-xs text-muted-foreground">
            <summary className="cursor-pointer">{hinweise.length} Hinweis{hinweise.length > 1 ? 'e' : ''} zur Pipeline</summary>
            <ul className="mt-1 list-disc pl-5">
                {hinweise.map((h) => (
                    <li key={h}>{h}</li>
                ))}
            </ul>
        </details>
    );
}

export function RunRow({ run }: { run: Run }) {
    return (
        <div className="border-b px-4 py-3 last:border-b-0">
            <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
                <StatusBadge status={run.status} />
                <Link href={repoUrl(run.repo, run.ref)} className="font-semibold hover:underline">
                    {run.repo}
                </Link>
                <code className="text-xs">{run.ref}</code>
                <Link href={commitUrl(run.repo, run.sha)} className="font-mono text-xs hover:underline">
                    {short(run.sha)}
                </Link>
                <span className="text-xs text-muted-foreground">
                    {run.author} · {clock(run.created)} · {run.id}
                </span>
                {(run.status === 'running' || run.status === 'manual') && (
                    <button
                        type="button"
                        className="ml-auto text-xs text-muted-foreground underline hover:text-foreground"
                        onClick={() => void senden(`/api/pipelines/${run.id}/abbrechen`).then(() => router.reload())}
                    >
                        Lauf abbrechen
                    </button>
                )}
            </div>
            <div className="mt-1 truncate text-sm">{run.message}</div>
            {run.note && <div className="text-xs text-muted-foreground">{run.note}</div>}
            <JobListe jobs={run.jobs} />
            <Hinweise hinweise={run.hinweise} />
        </div>
    );
}

export function Panel({ title, aside, children }: { title: string; aside?: ReactNode; children: ReactNode }) {
    return (
        <section className="min-w-0 overflow-hidden rounded-xl border bg-card">
            <header className="flex items-center justify-between gap-3 border-b px-4 py-2.5">
                <h2 className="text-xs font-medium tracking-wider text-muted-foreground uppercase">{title}</h2>
                {aside}
            </header>
            {children}
        </section>
    );
}

export function Empty({ children }: { children: ReactNode }) {
    return <div className="px-4 py-6 text-sm text-muted-foreground">{children}</div>;
}

export function SagaDown() {
    return (
        <div className="m-4 flex items-start gap-3 rounded-xl border border-amber-500/40 bg-amber-500/10 p-4 text-sm">
            <CircleAlert className="mt-0.5 size-4 shrink-0 text-amber-600 dark:text-amber-400" />
            <div>
                <div className="font-medium">Saga ist nicht erreichbar.</div>
                <div className="text-muted-foreground">
                    Der Kern antwortet nicht. Sobald er wieder läuft, erscheint diese Seite von selbst.
                </div>
            </div>
        </div>
    );
}
