import { Head } from '@inertiajs/react';
import { TokenVerwaltung } from '@/components/saga/tokens';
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
                <Head title="Runner" />
                <SagaDown />
            </>
        );
    }
    return (
        <>
            <Head title="Runner" />
            <div className="flex flex-col gap-4 p-4">
                <Panel title={`Runner (${state.runners.length})`} aside={<LiveDot live={live} />}>
                    {state.runners.length === 0 ? (
                        <Empty>
                            Kein Runner verbunden. Starten mit <code>saga runner -token-datei …</code>; Tags mit <code>-tags docker,ansible</code>.
                        </Empty>
                    ) : (
                        <div className="overflow-x-auto">
                            <table className="w-full text-sm">
                                <thead className="text-left text-xs text-muted-foreground">
                                    <tr>
                                        <th className="px-4 py-2 font-medium">Name</th>
                                        <th className="px-4 py-2 font-medium">Belegt</th>
                                        <th className="px-4 py-2 font-medium">Ausführung</th>
                                        <th className="px-4 py-2 font-medium">Tags</th>
                                        <th className="px-4 py-2 font-medium">Docker-Zugang</th>
                                        <th className="px-4 py-2 font-medium">Verbunden seit</th>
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
                                            <td className="px-4 py-2">{r.tags?.length ? r.tags.join(', ') : r.ohne_tags === false ? '–' : 'alle ohne Tags'}</td>
                                            <td className="px-4 py-2">{r.docker ? `${r.docker}${r.branches ? ', auch Branches' : ', nur main/Tags'}` : '–'}</td>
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
