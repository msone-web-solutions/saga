import { Head, Link, router } from '@inertiajs/react';
import { Empty, JobListe, LiveDot, Panel, SagaDown, StatusBadge } from '@/components/saga/parts';
import { Umgebungen } from '@/components/saga/umgebungen';
import { LaufUndZeitplaene } from '@/components/saga/zeitplaene';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { useSagaLive } from '@/hooks/use-saga-live';
import { commitUrl, repoUrl, short, when } from '@/lib/saga';
import type { Commit, Repo, SagaPage, Umgebung, Zeitplan } from '@/types/saga';

export default function RepoPage({ stream, down, repo, commits, umgebungen, zeitplaene, ...rest }: SagaPage<{ repo: Repo; ref: string; commits: Commit[]; umgebungen: Umgebung[]; zeitplaene: Zeitplan[] }>) {
    // "ref" ist in React ein reserviertes Prop, deshalb aus dem Rest lesen.
    const branch = (rest as { ref?: string }).ref ?? '';
    const live = useSagaLive(stream, down ? [] : ['repo', 'commits', 'umgebungen']);

    if (down || !repo || !commits) {
        return (
            <>
                <Head title="Repo" />
                <SagaDown />
            </>
        );
    }

    return (
        <>
            <Head title={repo.name} />
            <div className="flex flex-col gap-4 p-4">
                <div className="flex flex-wrap items-center justify-between gap-3">
                    <div className="flex flex-wrap items-baseline gap-3">
                        <h1 className="text-lg font-semibold">{repo.name}</h1>
                        <Link href={`/repos/${encodeURIComponent(repo.name)}/code?ref=${encodeURIComponent(branch)}`} className="text-sm hover:underline">
                            Code
                        </Link>
                        <Link href={`/repos/${encodeURIComponent(repo.name)}/mrs`} className="text-sm hover:underline">
                            Merge-Requests
                        </Link>
                    </div>
                    <div className="flex items-center gap-4">
                        <LiveDot live={live} />
                        <Select value={branch} onValueChange={(v) => router.get(repoUrl(repo.name, v), {}, { preserveScroll: true })}>
                            <SelectTrigger className="w-56" aria-label="Branch">
                                <SelectValue placeholder="Branch" />
                            </SelectTrigger>
                            <SelectContent>
                                {repo.branches.map((b) => (
                                    <SelectItem key={b.name} value={b.name}>
                                        {b.name}
                                    </SelectItem>
                                ))}
                            </SelectContent>
                        </Select>
                    </div>
                </div>

                {umgebungen && umgebungen.length > 0 && <Umgebungen repo={repo.name} umgebungen={umgebungen} />}

                <LaufUndZeitplaene repo={repo.name} branch={branch} zeitplaene={zeitplaene ?? []} />

                <Panel title={`Commits auf ${branch}`} aside={<span className="text-xs text-muted-foreground">{commits.length === 100 ? 'die letzten 100' : commits.length}</span>}>
                    {commits.length === 0 ? (
                        <Empty>Keine Commits auf diesem Branch.</Empty>
                    ) : (
                        commits.map((c) => (
                            <div key={c.sha} className="border-b px-4 py-3 last:border-b-0">
                                <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
                                    <StatusBadge status={c.pipeline?.status ?? 'none'} />
                                    <Link href={commitUrl(repo.name, c.sha)} className="font-mono text-xs hover:underline">
                                        {short(c.sha)}
                                    </Link>
                                    <Link href={commitUrl(repo.name, c.sha)} className="min-w-0 flex-1 truncate text-sm font-medium hover:underline">
                                        {c.subject}
                                    </Link>
                                    <span className="text-xs whitespace-nowrap text-muted-foreground">
                                        {c.author} · {when(c.time)}
                                    </span>
                                </div>
                                {c.pipeline?.note && <div className="mt-1 text-xs text-muted-foreground">{c.pipeline.note}</div>}
                                <JobListe jobs={c.pipeline?.jobs} />
                            </div>
                        ))
                    )}
                </Panel>
            </div>
        </>
    );
}

RepoPage.layout = { breadcrumbs: [{ title: 'Repos', href: '/repos' }, { title: 'Commits', href: '#' }] };
