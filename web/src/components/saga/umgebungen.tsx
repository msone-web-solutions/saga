import { Link, router } from '@inertiajs/react';
import { RotateCcw } from 'lucide-react';
import { useState } from 'react';
import { Panel, StatusBadge } from '@/components/saga/parts';
import { Button } from '@/components/ui/button';
import { senden } from '@/lib/api';
import { t } from '@/lib/i18n';
import { commitUrl, short, when } from '@/lib/saga';
import type { Umgebung } from '@/types/saga';

/** Umgebungen eines Repos: was wo läuft, die letzten Deploys und Zurückrollen. */
export function Umgebungen({ repo, umgebungen }: { repo: string; umgebungen: Umgebung[] }) {
    const [meldung, setMeldung] = useState('');
    const zurueck = async (jobId: string, sha: string, umgebung: string) => {
        const r = await senden<{ id: string }>(`/api/jobs/${jobId}/retry`);
        if (r.ok) {
            router.visit(`/jobs/${r.daten.id}`);
        } else {
            setMeldung(t('env.rollback_failed', { env: umgebung, sha: short(sha), status: r.status }));
        }
    };
    return (
        <Panel title={t('env.title')} aside={meldung ? <span className="text-xs text-red-600 dark:text-red-400">{meldung}</span> : undefined}>
            <div className="grid gap-px bg-border md:grid-cols-2">
                {umgebungen.map((u) => (
                    <div key={u.name} className="flex min-w-0 flex-col gap-2 bg-card px-4 py-3">
                        <div className="flex items-baseline justify-between gap-2">
                            <h3 className="font-semibold">{u.name}</h3>
                            {u.current ? (
                                <Link href={commitUrl(repo, u.current.sha)} className="font-mono text-xs hover:underline">
                                    {short(u.current.sha)}
                                </Link>
                            ) : (
                                <span className="text-xs text-muted-foreground">{t('env.no_green')}</span>
                            )}
                        </div>
                        <ul className="flex flex-col gap-1">
                            {u.history.slice(0, 5).map((d) => (
                                <li key={d.id} className="flex flex-wrap items-center gap-2 text-xs">
                                    <StatusBadge status={d.status} />
                                    <Link href={`/jobs/${d.job_id}`} className="font-mono hover:underline">
                                        {short(d.sha)}
                                    </Link>
                                    <span className="text-muted-foreground">
                                        {when(d.time)}
                                        {d.by ? ` · ${d.by}` : ''}
                                    </span>
                                    {d.status === 'success' && u.current && d.id !== u.current.id && (
                                        <Button size="sm" variant="ghost" className="h-6 px-2 text-xs" onClick={() => zurueck(d.job_id, d.sha, u.name)}>
                                            <RotateCcw className="size-3" /> {t('env.rollback')}
                                        </Button>
                                    )}
                                </li>
                            ))}
                        </ul>
                    </div>
                ))}
            </div>
        </Panel>
    );
}
