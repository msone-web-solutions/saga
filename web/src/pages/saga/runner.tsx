import { Head } from '@inertiajs/react';
import { TokenVerwaltung } from '@/components/saga/tokens';
import { t, tr } from '@/lib/i18n';
import { usePage } from '@/lib/inertia';
import { Empty, LiveDot, Panel, SagaDown } from '@/components/saga/parts';
import { useSagaLive } from '@/hooks/use-saga-live';
import { when } from '@/lib/saga';
import type { SagaPage, SagaState } from '@/types/saga';

export default function Runner({ stream, down, state }: SagaPage<{ state: SagaState }>) {
    const live = useSagaLive(stream, down ? [] : ['state']);
    const { auth } = usePage().props;
    if (down || !state) {
        return (
            <>
                <Head title={t('nav.runner')} />
                <SagaDown />
            </>
        );
    }
    return (
        <>
            <Head title={t('nav.runner')} />
            <div className="seite">
                <h1 className="seiten-titel">{t('nav.runner')}</h1>
                <Panel title={t('runner.title', { n: state.runners.length })} aside={<LiveDot live={live} />}>
                    {state.runners.length === 0 ? (
                        <Empty>{tr('runner.none', { cmd: <code>saga runner -token-file …</code>, tags: <code>-tags docker,ansible</code> })}</Empty>
                    ) : (
                        <div className="overflow-x-auto">
                            <table className="w-full text-sm">
                                <thead className="text-left text-xs text-muted-foreground">
                                    <tr>
                                        <th className="px-4 py-2 font-medium">{t('common.name')}</th>
                                        <th className="px-4 py-2 font-medium">{t('runner.col_busy')}</th>
                                        <th className="px-4 py-2 font-medium">{t('runner.col_executor')}</th>
                                        <th className="px-4 py-2 font-medium">{t('runner.col_tags')}</th>
                                        <th className="px-4 py-2 font-medium">{t('runner.col_docker')}</th>
                                        <th className="px-4 py-2 font-medium">{t('runner.col_connected')}</th>
                                    </tr>
                                </thead>
                                <tbody className="divide-y">
                                    {state.runners.map((r) => (
                                        <tr key={r.name}>
                                            <td className="px-4 py-2 font-medium">{r.name}</td>
                                            <td className="px-4 py-2 tabular-nums">
                                                {r.busy} / {r.slots}
                                            </td>
                                            <td className="px-4 py-2">{r.executor ?? 'container'}</td>
                                            <td className="px-4 py-2">{r.tags?.length ? r.tags.join(', ') : r.untagged === false ? '–' : t('runner.all_untagged')}</td>
                                            <td className="px-4 py-2">{r.docker ? `${r.docker}${r.branches ? t('runner.docker_branches') : t('runner.docker_main')}` : '–'}</td>
                                            <td className="px-4 py-2 text-muted-foreground">{when(r.connected)}</td>
                                        </tr>
                                    ))}
                                </tbody>
                            </table>
                        </div>
                    )}
                </Panel>
                {(auth.user as { admin?: boolean } | null)?.admin && <TokenVerwaltung />}
            </div>
        </>
    );
}
