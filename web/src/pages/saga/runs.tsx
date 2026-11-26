import { Head } from '@inertiajs/react';
import { Empty, LiveDot, Panel, RunRow, SagaDown } from '@/components/saga/parts';
import { useSagaLive } from '@/hooks/use-saga-live';
import type { SagaPage, SagaState } from '@/types/saga';

export default function Runs({ stream, down, state }: SagaPage<{ state: SagaState }>) {
    const live = useSagaLive(stream, down ? [] : ['state']);

    if (down || !state) {
        return (
            <>
                <Head title="Läufe" />
                <SagaDown />
            </>
        );
    }

    return (
        <>
            <Head title="Läufe" />
            <div className="flex flex-col gap-4 p-4">
                <div className="flex items-center justify-between">
                    <h1 className="text-lg font-semibold">Läufe</h1>
                    <LiveDot live={live} />
                </div>
                <Panel title="Neueste zuerst" aside={<span className="text-xs text-muted-foreground">{state.pipelines.length} von {state.total_pipelines}</span>}>
                    {state.pipelines.length === 0 ? <Empty>Noch kein Push.</Empty> : state.pipelines.map((p) => <RunRow key={p.id} run={p} />)}
                </Panel>
            </div>
        </>
    );
}

Runs.layout = { breadcrumbs: [{ title: 'Läufe', href: '/runs' }] };
