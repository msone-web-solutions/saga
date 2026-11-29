import { Head, Link } from '@inertiajs/react';
import { GitBranch, GitCommitHorizontal } from 'lucide-react';
import { Empty, LiveDot, SagaDown } from '@/components/saga/parts';
import { useSagaLive } from '@/hooks/use-saga-live';
import { t } from '@/lib/i18n';
import { repoUrl, short } from '@/lib/saga';
import type { Repo, SagaPage } from '@/types/saga';

export default function Repos({ stream, down, repos }: SagaPage<{ repos: Repo[] }>) {
    const live = useSagaLive(stream, down ? [] : ['repos']);

    if (down || !repos) {
        return (
            <>
                <Head title={t('nav.repos')} />
                <SagaDown />
            </>
        );
    }

    return (
        <>
            <Head title={t('nav.repos')} />
            <div className="flex flex-col gap-4 p-4">
                <div className="flex items-center justify-between">
                    <h1 className="text-lg font-semibold">{t('nav.repos')}</h1>
                    <LiveDot live={live} />
                </div>
                {repos.length === 0 ? (
                    <div className="rounded-xl border bg-card">
                        <Empty>{t('repos.empty')}</Empty>
                    </div>
                ) : (
                    <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
                        {repos.map((r) => (
                            <Link key={r.name} href={repoUrl(r.name)} className="rounded-xl border bg-card p-4 hover:border-sky-500">
                                <div className="text-base font-semibold">{r.name}</div>
                                <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-sm text-muted-foreground">
                                    <span className="inline-flex items-center gap-1.5">
                                        <GitCommitHorizontal className="size-4" />
                                        {t('repos.commits', { n: r.commits })}
                                    </span>
                                    <span className="inline-flex items-center gap-1.5">
                                        <GitBranch className="size-4" />
                                        {t('repos.branches', { n: r.branches.length })}
                                    </span>
                                </div>
                                {r.branches[0] && (
                                    <div className="mt-2 font-mono text-xs text-muted-foreground">
                                        {r.branches[0].name} · {short(r.branches[0].sha)}
                                    </div>
                                )}
                            </Link>
                        ))}
                    </div>
                )}
            </div>
        </>
    );
}
