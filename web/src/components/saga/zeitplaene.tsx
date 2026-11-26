import { router } from '@inertiajs/react';
import { CalendarClock, Play, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { Panel } from '@/components/saga/parts';
import { Button } from '@/components/ui/button';
import { senden } from '@/lib/api';
import { when } from '@/lib/saga';
import type { Zeitplan } from '@/types/saga';

/** Lauf per Hand starten (wie „Run pipeline“) und Zeitpläne des Repos. */
export function LaufUndZeitplaene({ repo, branch, zeitplaene }: { repo: string; branch: string; zeitplaene: Zeitplan[] }) {
    const [meldung, setMeldung] = useState('');
    const starten = async () => {
        const r = await senden<{ id: string }>(`/api/repos/${encodeURIComponent(repo)}/laeufe`, { ref: branch });
        setMeldung(r.ok ? `Lauf ${r.daten.id} für ${branch} gestartet.` : `Start hat nicht geklappt (${r.status}).`);
        router.reload();
    };
    const loeschen = async (z: Zeitplan) => {
        const r = await senden(`/api/zeitplaene/${z.id}`, undefined, 'DELETE');
        setMeldung(r.ok ? `Zeitplan ${z.cron} gelöscht.` : `Löschen hat nicht geklappt (${r.status}).`);
        router.reload();
    };
    return (
        <Panel
            title="Läufe und Zeitpläne"
            aside={
                <Button size="sm" variant="outline" onClick={starten} disabled={!branch}>
                    <Play /> Lauf für {branch || '…'} starten
                </Button>
            }
        >
            {zeitplaene.length === 0 ? (
                <p className="px-4 py-3 text-sm text-muted-foreground">
                    Keine Zeitpläne. Anlegen mit <code>saga zeitplan neu -repo {repo} -cron "0 3 * * *"</code>.
                </p>
            ) : (
                <ul className="divide-y">
                    {zeitplaene.map((z) => (
                        <li key={z.id} className="flex flex-wrap items-center gap-3 px-4 py-2 text-sm">
                            <CalendarClock className="size-4 text-muted-foreground" />
                            <code>{z.cron}</code>
                            <span>auf {z.ref}</span>
                            {z.text && <span className="text-muted-foreground">{z.text}</span>}
                            <span className="ml-auto text-xs text-muted-foreground">
                                {z.naechster ? `nächster ${when(z.naechster)}` : 'aus'}
                                {z.letzter ? ` · zuletzt ${when(z.letzter)}` : ''}
                            </span>
                            <Button size="icon" variant="ghost" aria-label={`Zeitplan ${z.cron} löschen`} onClick={() => loeschen(z)}>
                                <Trash2 />
                            </Button>
                        </li>
                    ))}
                </ul>
            )}
            {meldung && <p className="border-t px-4 py-2 text-xs" role="status">{meldung}</p>}
        </Panel>
    );
}
