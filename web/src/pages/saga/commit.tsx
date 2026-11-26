import { Head, Link } from '@inertiajs/react';
import { DiffView, diffHead } from '@/components/saga/diff-view';
import { JobChip, LiveDot, SagaDown, StatusBadge } from '@/components/saga/parts';
import { useSagaLive } from '@/hooks/use-saga-live';
import { repoUrl, when } from '@/lib/saga';
import type { Run, SagaPage } from '@/types/saga';

export default function CommitPage({ stream, down, repo, sha, diff, pipeline }: SagaPage<{ repo: string; sha: string; diff: string; pipeline: Run | null }>) {
    const live = useSagaLive(stream, down ? [] : ['pipeline']);

    if (down || !repo || !sha || diff === undefined) {
        return (
            <>
                <Head title="Commit" />
                <SagaDown />
            </>
        );
    }

    const head = diffHead(diff);
    const [subject, ...body] = head.message.split('\n');

    return (
        <>
            <Head title={subject || sha.slice(0, 8)} />
            <div className="flex flex-col gap-4 p-4">
                <div className="rounded-xl border bg-card p-4">
                    <div className="flex flex-wrap items-start justify-between gap-3">
                        <h1 className="min-w-0 text-lg font-semibold break-words">{subject}</h1>
                        <LiveDot live={live} />
                    </div>
                    {body.join('\n').trim() && <pre className="mt-2 font-sans text-sm whitespace-pre-wrap text-muted-foreground">{body.join('\n').trim()}</pre>}
                    <div className="mt-3 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
                        <Link href={repoUrl(repo)} className="font-medium text-foreground hover:underline">
                            {repo}
                        </Link>
                        <code className="break-all">{sha}</code>
                        <span>{head.author}</span>
                        {head.date && <span>{when(head.date)}</span>}
                    </div>
                    <div className="mt-3 flex flex-wrap items-center gap-2">
                        <StatusBadge status={pipeline?.status ?? 'none'} />
                        {pipeline?.note && <span className="text-xs text-muted-foreground">{pipeline.note}</span>}
                        {pipeline?.jobs?.map((j) => (
                            <JobChip key={j.id} job={j} />
                        ))}
                    </div>
                </div>
                <DiffView diff={diff} />
            </div>
        </>
    );
}

CommitPage.layout = { breadcrumbs: [{ title: 'Repos', href: '/repos' }, { title: 'Commit', href: '#' }] };
