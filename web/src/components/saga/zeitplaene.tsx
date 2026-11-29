import { router } from '@inertiajs/react';
import { CalendarClock, Play, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { Panel } from '@/components/saga/parts';
import { Button } from '@/components/ui/button';
import { senden } from '@/lib/api';
import { t, tr } from '@/lib/i18n';
import { when } from '@/lib/saga';
import type { Zeitplan } from '@/types/saga';

/** Lauf per Hand starten (wie „Run pipeline“) und Zeitpläne des Repos. */
export function LaufUndZeitplaene({ repo, branch, zeitplaene }: { repo: string; branch: string; zeitplaene: Zeitplan[] }) {
    const [meldung, setMeldung] = useState('');
    const starten = async () => {
        const r = await senden<{ id: string }>(`/api/repos/${encodeURIComponent(repo)}/pipelines`, { ref: branch });
        setMeldung(r.ok ? t('sched.started', { id: r.daten.id, branch }) : t('sched.start_failed', { status: r.status }));
        router.reload();
    };
    const loeschen = async (z: Zeitplan) => {
        const r = await senden(`/api/schedules/${z.id}`, undefined, 'DELETE');
        setMeldung(r.ok ? t('sched.deleted', { cron: z.cron }) : t('sched.delete_failed', { status: r.status }));
        router.reload();
    };
    return (
        <Panel
            title={t('sched.title')}
            aside={
                <Button size="sm" variant="outline" onClick={starten} disabled={!branch} title={branch}>
                    <Play /> {t('sched.run_for', { branch: branch || '…' })}
                </Button>
            }
        >
            {zeitplaene.length === 0 ? (
                <p className="px-4 py-3 text-sm text-muted-foreground">
                    {tr('sched.none', { cmd: <code>saga schedule new -repo {repo} -cron "0 3 * * *"</code> })}
                </p>
            ) : (
                <ul className="divide-y">
                    {zeitplaene.map((z) => (
                        <li key={z.id} className="flex flex-wrap items-center gap-3 px-4 py-2 text-sm">
                            <CalendarClock className="size-4 text-muted-foreground" />
                            <code>{z.cron}</code>
                            <span>{t('sched.on', { ref: z.ref })}</span>
                            {z.text && <span className="text-muted-foreground">{z.text}</span>}
                            <span className="ml-auto text-xs text-muted-foreground">
                                {z.next ? t('sched.next', { when: when(z.next) }) : t('sched.off')}
                                {z.last ? t('sched.last', { when: when(z.last) }) : ''}
                            </span>
                            <Button size="icon" variant="ghost" aria-label={t('sched.delete', { cron: z.cron })} onClick={() => loeschen(z)}>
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
