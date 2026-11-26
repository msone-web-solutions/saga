import { Head, Link, router } from '@inertiajs/react';
import { Check, GitMerge, X } from 'lucide-react';
import type { FormEvent } from 'react';
import { useState } from 'react';
import { DiffView } from '@/components/saga/diff-view';
import { Empty, Hinweise, JobListe, LiveDot, Panel, SagaDown, StatusBadge } from '@/components/saga/parts';
import { Button } from '@/components/ui/button';
import { useSagaLive } from '@/hooks/use-saga-live';
import { senden } from '@/lib/api';
import { usePage } from '@/lib/inertia';
import { commitUrl, short, when } from '@/lib/saga';
import { mrKlasse, mrStatus } from '@/pages/saga/mrs';
import type { MRAnsicht, SagaPage } from '@/types/saga';

export default function MRSeite({ stream, down, repo, ansicht }: SagaPage<{ repo: string; ansicht: MRAnsicht }>) {
    const live = useSagaLive(stream, down ? [] : ['ansicht']);
    const { auth } = usePage().props;
    const [text, setText] = useState('');
    const [meldung, setMeldung] = useState('');
    if (down || !ansicht || !repo) {
        return (
            <>
                <Head title="Merge-Request" />
                <SagaDown />
            </>
        );
    }
    const { mr, head, lauf } = ansicht;
    const landungen = ansicht.landungen ?? [];
    const commits = ansicht.commits ?? [];
    const ich = `nutzer:${auth.user?.name ?? ''}`;
    const basis = `/api/repos/${encodeURIComponent(repo)}/mrs/${mr.nr}`;
    const tun = async (aktion: string, daten?: unknown) => {
        const r = await senden<{ fehler?: string }>(`${basis}/${aktion}`, daten ?? {});
        if (!r.ok) {
            setMeldung(r.daten.fehler || `Hat nicht geklappt (${r.status}).`);
        } else {
            setMeldung('');
        }
        router.reload();
        return r.ok;
    };
    const kommentieren = async (e: FormEvent) => {
        e.preventDefault();
        if (await tun('kommentare', { text })) setText('');
    };
    const habeFreigegeben = mr.freigaben.some((f) => f.von === ich && f.sha === head);
    const offen = mr.status === 'offen';
    return (
        <>
            <Head title={`!${mr.nr} ${mr.titel}`} />
            <div className="flex flex-col gap-4 p-4">
                <div className="rounded-xl border bg-card p-4">
                    <div className="flex flex-wrap items-center justify-between gap-3">
                        <div className="flex min-w-0 flex-wrap items-baseline gap-2">
                            <span className={`text-sm font-medium ${mrKlasse[mr.status]}`}>{mrStatus[mr.status]}</span>
                            <h1 className="text-lg font-semibold">
                                !{mr.nr} {mr.titel}
                            </h1>
                        </div>
                        <LiveDot live={live} />
                    </div>
                    <div className="mt-1 text-sm text-muted-foreground">
                        <code>{mr.branch}</code> → <code>{mr.ziel}</code> · von {mr.autor} · {when(mr.erstellt)} · Stand{' '}
                        {head ? (
                            <Link href={commitUrl(repo, head)} className="font-mono hover:underline">
                                {short(head)}
                            </Link>
                        ) : (
                            'Branch gelöscht'
                        )}
                    </div>
                    {mr.text && <p className="mt-3 text-sm whitespace-pre-wrap">{mr.text}</p>}
                    <div className="mt-4 flex flex-wrap items-center gap-2">
                        <span className="text-sm">
                            Freigaben {ansicht.freigaben_gueltig}
                            {ansicht.freigaben_noetig > 0 ? ` von ${ansicht.freigaben_noetig} nötig` : ''}
                        </span>
                        {mr.freigaben.map((f) => (
                            <span key={f.von} className={`rounded-full border px-2 py-0.5 text-xs ${f.sha === head ? 'text-emerald-600 dark:text-emerald-400' : 'text-muted-foreground line-through'}`} title={f.sha === head ? 'gilt für den aktuellen Stand' : 'gilt nur für einen älteren Stand'}>
                                {f.von}
                            </span>
                        ))}
                        <span className="grow" />
                        {offen && mr.autor !== ich && !habeFreigegeben && (
                            <Button size="sm" variant="outline" onClick={() => tun('freigeben')}>
                                <Check /> Freigeben
                            </Button>
                        )}
                        {offen && habeFreigegeben && (
                            <Button size="sm" variant="ghost" onClick={() => tun('zuruecknehmen')}>
                                Freigabe zurücknehmen
                            </Button>
                        )}
                        {offen && (
                            <Button size="sm" onClick={() => tun('landen')} disabled={ansicht.freigaben_gueltig < ansicht.freigaben_noetig}>
                                <GitMerge /> Landen
                            </Button>
                        )}
                        {offen && (
                            <Button size="sm" variant="ghost" onClick={() => tun('schliessen')}>
                                <X /> Schließen
                            </Button>
                        )}
                        {mr.status === 'geschlossen' && (
                            <Button size="sm" variant="outline" onClick={() => tun('oeffnen')}>
                                Wieder öffnen
                            </Button>
                        )}
                    </div>
                    {meldung && <p className="mt-2 text-sm text-red-600 dark:text-red-400">{meldung}</p>}
                </div>

                <Panel title="Lauf und Landungen">
                    <div className="px-4 py-3">
                        {lauf ? (
                            <>
                                <div className="flex items-center gap-2 text-sm">
                                    <StatusBadge status={lauf.status} /> Lauf {lauf.id} auf <code>{lauf.ref}</code>
                                </div>
                                <JobListe jobs={lauf.jobs} />
                                <Hinweise hinweise={lauf.hinweise} />
                            </>
                        ) : (
                            <p className="text-sm text-muted-foreground">Für diesen Stand gibt es noch keinen Lauf.</p>
                        )}
                        {landungen.length > 0 && (
                            <ul className="mt-3 flex flex-col gap-1 text-xs">
                                {landungen.map((l) => (
                                    <li key={l.id}>
                                        {l.id}: <StatusBadge status={l.status === 'gelandet' ? 'gelandet' : l.status === 'rot' ? 'failed' : 'running'} /> {l.note}
                                    </li>
                                ))}
                            </ul>
                        )}
                    </div>
                </Panel>

                <Panel title={`Commits (${commits.length})`}>
                    {commits.length === 0 ? (
                        <Empty>Keine Commits gegenüber {mr.ziel}.</Empty>
                    ) : (
                        <ul className="divide-y text-sm">
                            {commits.map((c) => (
                                <li key={c.sha} className="flex gap-3 px-4 py-2">
                                    <Link href={commitUrl(repo, c.sha)} className="font-mono text-xs hover:underline">
                                        {short(c.sha)}
                                    </Link>
                                    <span className="min-w-0 flex-1 truncate">{c.subject}</span>
                                    <span className="text-xs text-muted-foreground">{c.author}</span>
                                </li>
                            ))}
                        </ul>
                    )}
                </Panel>

                <Panel title={`Diskussion (${mr.kommentare.length})`}>
                    <ul className="divide-y">
                        {mr.kommentare.map((k) => (
                            <li key={k.id} className="px-4 py-3 text-sm">
                                <div className="text-xs text-muted-foreground">
                                    {k.von} · {when(k.zeit)}
                                    {k.datei ? ` · ${k.datei}${k.zeile ? `:${k.zeile}` : ''}` : ''}
                                    {k.sha && k.sha !== head ? ` · zu ${short(k.sha)}` : ''}
                                </div>
                                <p className="mt-1 whitespace-pre-wrap">{k.text}</p>
                            </li>
                        ))}
                    </ul>
                    <form onSubmit={kommentieren} className="flex flex-col gap-2 border-t p-4">
                        <label htmlFor="mr-kommentar" className="text-sm">
                            Kommentar
                        </label>
                        <textarea id="mr-kommentar" rows={3} required value={text} onChange={(e) => setText(e.target.value)} className="rounded-md border bg-transparent p-2 text-sm" />
                        <Button type="submit" size="sm" variant="outline" className="self-start">
                            Kommentieren
                        </Button>
                    </form>
                </Panel>

                <DiffView diff={ansicht.diff} />
            </div>
        </>
    );
}
