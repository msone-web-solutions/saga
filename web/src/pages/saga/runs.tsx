import { Head } from '@inertiajs/react';
import { Empty, LiveDot, Panel, RunRow, SagaDown } from '@/components/saga/parts';
import { useSagaLive } from '@/hooks/use-saga-live';
import { t } from '@/lib/i18n';
import type { SagaPage, SagaState } from '@/types/saga';

export default function Runs({ stream, down, state }: SagaPage<{ state: SagaState }>) {
    const live = useSagaLive(stream, down ? [] : ['state']);

    if (down || !state) {
        return (
            <>
                <Head title={t('nav.pipelines')} />
                <SagaDown />
            </>
        );
    }

    return (
        <>
            <Head title={t('nav.pipelines')} />
            <div className="seite">
                <div className="flex items-center justify-between">
                    <h1 className="seiten-titel">{t('nav.pipelines')}</h1>
                    <LiveDot live={live} />
                </div>
                <Panel title={t('runs.newest_first')} aside={<span className="text-xs text-muted-foreground">{t('runs.count', { shown: state.pipelines.length, total: state.total_pipelines })}</span>}>
                    {state.pipelines.length === 0 ? <Empty>{t('runs.empty')}</Empty> : state.pipelines.map((p) => <RunRow key={p.id} run={p} />)}
                </Panel>
            </div>
        </>
    );
}
