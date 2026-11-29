import { Head, Link, router } from '@inertiajs/react';
import { Download, Play, RotateCcw } from 'lucide-react';
import { useState } from 'react';
import { Button } from '@/components/ui/button';
import { senden } from '@/lib/api';
import { t } from '@/lib/i18n';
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

function Aktionen({ job, fertig, artefakt }: { job: Job; fertig: boolean; artefakt: boolean }) {
    const [laeuft, setLaeuft] = useState(false);
    const [fehler, setFehler] = useState('');
    const tun = async (was: 'start' | 'retry') => {
        setLaeuft(true);
        setFehler('');
        const r = await senden<Job>(`/api/jobs/${job.id}/${was}`);
        setLaeuft(false);
        if (!r.ok) {
            setFehler(t('common.failed_status', { status: r.status }));
            return;
        }
        router.visit(`/jobs/${r.daten.id}`);
    };
    return (
        <>
            {job.status === 'manual' && (
                <Button size="sm" disabled={laeuft} onClick={() => tun('start')}>
                    <Play /> {t('job.start')}
                </Button>
            )}
            {fertig && !job.replaced_by && (
                <Button size="sm" variant="outline" disabled={laeuft} onClick={() => tun('retry')}>
                    <RotateCcw /> {t('job.retry')}
                </Button>
            )}
            {artefakt && (
                <Button size="sm" variant="outline" asChild>
                    <a href={`/api/jobs/${job.id}/artifact`}>
                        <Download /> {t('job.artifacts')}
                    </a>
                </Button>
            )}
            {fehler && <span className="text-xs text-red-600 dark:text-red-400">{fehler}</span>}
        </>
    );
}

export default function JobPage({ stream, down, job, pipeline, log }: SagaPage<{ job: Job; pipeline: Run | null; log: string }>) {
    const live = useSagaLive(stream, down ? [] : ['job', 'pipeline', 'log']);

    if (down || !job) {
        return (
            <>
                <Head title={t('job.head')} />
                <SagaDown />
            </>
        );
    }

    const active = job.status === 'running' || job.status === 'queued';
    const fertig = ['success', 'failed', 'canceled', 'skipped'].includes(job.status);
    const artefakt = (job.artifact_bytes ?? 0) > 0 || !!job.artifacts_from;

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
                        <div className="flex flex-wrap items-center gap-2">
                            <Aktionen job={job} fertig={fertig} artefakt={artefakt} />
                            <LiveDot live={live} />
                        </div>
                    </div>
                    {pipeline && <div className="mt-1 truncate text-sm text-muted-foreground">{pipeline.message}</div>}
                    <dl className="mt-4 grid grid-cols-2 gap-4 md:grid-cols-4 lg:grid-cols-8">
                        <Fact label={t('job.repo')}>
                            <Link href={repoUrl(job.repo, job.ref)} className="hover:underline">
                                {job.repo}
                            </Link>
                        </Fact>
                        <Fact label={t('job.branch')}>{job.ref}</Fact>
                        <Fact label={t('job.commit')}>
                            <Link href={commitUrl(job.repo, job.sha)} className="font-mono hover:underline">
                                {short(job.sha)}
                            </Link>
                        </Fact>
                        <Fact label={t('job.image')}>{job.image ? `${job.image}${job.sandbox ? ` (${job.sandbox})` : ''}` : t('job.on_runner')}</Fact>
                        <Fact label={t('job.stage')}>{job.stage || '–'}</Fact>
                        {job.environment && <Fact label={t('job.environment')}>{job.environment}</Fact>}
                        <Fact label={t('job.runner')}>{job.runner || '–'}</Fact>
                        <Fact label={t('job.start_after')}>{job.started ? ms(job.start_ms) : '–'}</Fact>
                        <Fact label={t('job.duration')}>{job.finished && job.started ? ms(job.duration_ms) : active ? t('job.running') : '–'}</Fact>
                    </dl>
                    <div className="mt-3 text-xs text-muted-foreground">
                        {t('job.queued_at', { when: when(job.queued) })}
                        {job.started_by ? t('job.started_by', { who: job.started_by }) : ''}
                        {job.reused_from ? t('job.reused_from', { id: job.reused_from }) : ''}
                        {job.replaced_by ? t('job.was_retried') : ''}
                    </div>
                    {job.replaced_by && (
                        <Link href={`/jobs/${job.replaced_by}`} className="mt-1 inline-block text-xs underline">
                            {t('job.to_retry', { id: job.replaced_by })}
                        </Link>
                    )}
                </div>
                <Panel title={t('job.log')}>
                    <LogView stream={stream} jobId={job.id} initial={log ?? ''} follow={active} />
                </Panel>
            </div>
        </>
    );
}

