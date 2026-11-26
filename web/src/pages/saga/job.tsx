import { Head, Link } from '@inertiajs/react';
import { LogView } from '@/components/saga/log-view';
import { LiveDot, Panel, SagaDown, StatusBadge } from '@/components/saga/parts';
import { useSagaLive } from '@/hooks/use-saga-live';
import { commitUrl, ms, repoUrl, short, when } from '@/lib/saga';
import type { Job, Run, SagaPage } from '@/types/saga';

function Fact({ label, children }: { label: string; children: React.ReactNode }) {
    return (
        <div>
            <dt className="text-xs tracking-wider text-muted-foreground uppercase">{label}</dt>
            <dd className="mt-0.5 text-sm">{children}</dd>
        </div>
    );
}

export default function JobPage({ stream, down, job, pipeline, log }: SagaPage<{ job: Job; pipeline: Run | null; log: string }>) {
    const live = useSagaLive(stream, down ? [] : ['job', 'pipeline', 'log']);

    if (down || !job) {
        return (
            <>
                <Head title="Job" />
                <SagaDown />
            </>
        );
    }

    const active = job.status === 'running' || job.status === 'queued';

    return (
        <>
            <Head title={`${job.name} · ${job.repo}`} />
            <div className="flex flex-col gap-4 p-4">
                <div className="rounded-xl border bg-card p-4">
                    <div className="flex flex-wrap items-center justify-between gap-3">
                        <div className="flex flex-wrap items-center gap-2">
                            <StatusBadge status={job.status} />
                            <h1 className="text-lg font-semibold">{job.name}</h1>
                            <span className="text-sm text-muted-foreground">{job.id}</span>
                        </div>
                        <LiveDot live={live} />
                    </div>
                    {pipeline && <div className="mt-1 truncate text-sm text-muted-foreground">{pipeline.message}</div>}
                    <dl className="mt-4 grid grid-cols-2 gap-4 md:grid-cols-4 lg:grid-cols-7">
                        <Fact label="Repo">
                            <Link href={repoUrl(job.repo, job.ref)} className="hover:underline">
                                {job.repo}
                            </Link>
                        </Fact>
                        <Fact label="Branch">{job.ref}</Fact>
                        <Fact label="Commit">
                            <Link href={commitUrl(job.repo, job.sha)} className="font-mono hover:underline">
                                {short(job.sha)}
                            </Link>
                        </Fact>
                        <Fact label="Umgebung">{job.image ? `${job.image}${job.sandbox ? ` (${job.sandbox})` : ''}` : 'direkt auf dem Runner'}</Fact>
                        <Fact label="Runner">{job.runner || '–'}</Fact>
                        <Fact label="Start nach">{job.started ? ms(job.start_ms) : '–'}</Fact>
                        <Fact label="Dauer">{job.finished && job.started ? ms(job.duration_ms) : active ? 'läuft' : '–'}</Fact>
                    </dl>
                    <div className="mt-3 text-xs text-muted-foreground">eingereiht {when(job.queued)}</div>
                </div>
                <Panel title="Log">
                    <LogView stream={stream} jobId={job.id} initial={log ?? ''} follow={active} />
                </Panel>
            </div>
        </>
    );
}

JobPage.layout = { breadcrumbs: [{ title: 'Läufe', href: '/runs' }, { title: 'Job', href: '#' }] };
