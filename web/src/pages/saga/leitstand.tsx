import { Head, Link } from '@inertiajs/react';
import { ArrowRight, Search } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { Panel } from '@/components/saga/parts';
import { Dauer, de, FARBE, GRAU, Geteilt, NAME, uhr } from '@/components/saga/nordlicht/anzeigen';
import { landingText, locale, t, tr } from '@/lib/i18n';
import { cn } from '@/lib/utils';
import type { MetricHead, MetricRun, Metrics } from '@/types/saga';

/** Holt die Kennzahlen jede Sekunde, solange die Seite sichtbar ist. */
function useLeitstand(start: Metrics | undefined) {
    const [daten, setDaten] = useState<Metrics | undefined>(start);
    const [live, setLive] = useState(start !== undefined);

    useEffect(() => {
        let stop = false, timer = 0, unterwegs = false;
        const holen = async () => {
            if (unterwegs) {
                return;
            }
            unterwegs = true;
            if (!document.hidden) {
                try {
                    const res = await fetch('/api/metrics?minutes=60', { headers: { Accept: 'application/json' }, credentials: 'same-origin' });
                    if (!res.ok) {
                        throw new Error(String(res.status));
                    }
                    const neu = (await res.json()) as Metrics;
                    if (!stop) {
                        setDaten(neu);
                        setLive(true);
                    }
                } catch {
                    if (!stop) {
                        setLive(false);
                    }
                }
            }
            unterwegs = false;
            if (!stop) {
                timer = window.setTimeout(holen, 1000);
            }
        };
        const sichtbar = () => {
            if (!document.hidden) {
                window.clearTimeout(timer);
                void holen();
            }
        };
        document.addEventListener('visibilitychange', sichtbar);
        void holen();

        return () => {
            stop = true;
            window.clearTimeout(timer);
            document.removeEventListener('visibilitychange', sichtbar);
        };
    }, []);

    return { daten, live };
}

type Stand = MetricHead & { key: string; verlauf: MetricRun['status'][]; dauer: number };

/** Punkt in Statusfarbe; der Text daneben trägt die Bedeutung, nie die Farbe allein. */
function Punkt({ status, puls }: { status: string; puls?: boolean }) {
    return <span aria-hidden="true" className={cn('inline-block size-2 shrink-0 rounded-full', puls && 'signal-puls')} style={{ background: FARBE[status] ?? GRAU }} />;
}

function Kennzahl({ titel, children, unter, anteil }: { titel: string; children: React.ReactNode; unter: React.ReactNode; anteil?: number }) {
    return (
        <article className="flex min-w-0 flex-col gap-3 rounded-xl border bg-card p-4 md:p-5">
            <h2 className="text-sm text-ink-2">{titel}</h2>
            <div className="gross-zahl text-3xl text-ink md:text-4xl">{children}</div>
            {anteil !== undefined && (
                <div className="h-1 overflow-hidden rounded-full bg-paper-3" aria-hidden="true">
                    <div className="marken-linie h-full origin-left" style={{ transform: `scaleX(${Math.max(0, Math.min(1, anteil))})` }} />
                </div>
            )}
            <p className="mt-auto truncate font-mono text-xs text-ink-3">{unter}</p>
        </article>
    );
}

function Verlaufsbalken({ verlauf }: { verlauf: string[] }) {
    return (
        <span role="img" className="inline-flex items-end gap-0.5" aria-label={verlauf.length ? verlauf.map(NAME).join(', ') : t('dash.no_result')}>
            {Array.from({ length: 5 }, (_, i) => {
                const s = verlauf[verlauf.length - 5 + i];

                return <span key={i} className="h-3 w-1.5 rounded-sm" style={{ background: s ? (FARBE[s] ?? GRAU) : 'var(--line)' }} />;
            })}
        </span>
    );
}

export default function Leitstand({ metrics }: { down: boolean; metrics?: Metrics }) {
    const { daten, live } = useLeitstand(metrics);
    const [auswahl, setAuswahl] = useState<string | null>(null);
    const [filter, setFilter] = useState('');
    const [jetzt, setJetzt] = useState(() => new Date());

    useEffect(() => {
        const iv = window.setInterval(() => setJetzt(new Date()), 1000);

        return () => window.clearInterval(iv);
    }, []);

    // Die 18 zuletzt aktiven Branches, neueste zuerst; je Branch die letzten Läufe.
    const { staende, laeufe } = useMemo(() => {
        const laeufe = new Map<string, MetricRun[]>();
        for (const r of daten?.recent ?? []) {
            const k = `${r.repo}/${r.ref}`;
            laeufe.set(k, [...(laeufe.get(k) ?? []), r]);
        }
        const staende: Stand[] = (daten?.heads ?? [])
            .filter((h) => !h.ref.startsWith('land/'))
            .sort((a, b) => Date.parse(b.created) - Date.parse(a.created))
            .slice(0, 18)
            .map((h) => {
                const key = `${h.repo}/${h.ref}`, liste = laeufe.get(key) ?? [], letzte = liste[0];

                return {
                    ...h, key,
                    verlauf: liste.slice(0, 5).map((r) => r.status).reverse(),
                    dauer: letzte?.finished ? Date.parse(letzte.finished) - Date.parse(letzte.created) : 0,
                };
            });

        return { staende, laeufe };
    }, [daten]);

    const sichtbar = filter ? staende.filter((s) => `${s.repo}/${s.ref} ${s.repo} ${s.ref}`.toLowerCase().includes(filter)) : staende;
    const gewaehlt = staende.find((s) => s.key === auswahl)
        ?? staende.find((s) => s.status === 'running')
        ?? staende.find((s) => s.status === 'failed')
        ?? staende[0];

    const kopf = (
        <div className="flex flex-wrap items-end justify-between gap-4">
            <h1 className="seiten-titel">{t('nav.dashboard')}</h1>
            <div className="flex items-center gap-4 font-mono text-xs text-ink-3">
                <span role="status" className="inline-flex items-center gap-2 rounded-full border px-3 py-1.5">
                    <span className={cn('size-2 rounded-full', live ? 'signal-puls bg-ok' : 'bg-wait')} aria-hidden="true" />
                    {live ? t('dash.live') : t('dash.offline')}
                </span>
                <time className="tabular-nums">{jetzt.toLocaleTimeString(locale())}</time>
            </div>
        </div>
    );

    if (!daten) {
        return (
            <div className="seite">
                <Head title={t('nav.dashboard')} />
                {kopf}
                <section className="max-w-xl rounded-xl border border-wait/40 bg-wait/10 p-6">
                    <h2 className="text-lg font-medium text-ink">{t('dash.down')}</h2>
                    <p className="mt-2 text-sm text-ink-2">{tr('dash.down_text', { cmd: <code className="font-mono text-ink">./dienste.sh installieren</code> })}</p>
                </section>
            </div>
        );
    }

    const tot = daten.totals, fertig = tot.success + tot.failed;
    const plaetze = daten.runners.reduce((n, r) => n + r.slots, 0), belegt = daten.runners.reduce((n, r) => n + r.busy, 0);
    const warmQ = tot.warm + tot.cold ? tot.warm / (tot.warm + tot.cold) : 0;
    const gruenQ = fertig ? tot.success / fertig : 0;
    const halb = daten.buckets.length / 2;
    const vorne = daten.buckets.slice(0, halb).reduce((n, b) => n + b.pushes, 0), hinten = daten.buckets.slice(halb).reduce((n, b) => n + b.pushes, 0);
    const maxB = Math.max(1, ...daten.buckets.map((b) => b.pushes));
    const selRuns = gewaehlt ? laeufe.get(gewaehlt.key) ?? [] : [];
    const selFertig = selRuns.filter((r) => r.status === 'success' || r.status === 'failed');
    const selGruen = selFertig.filter((r) => r.status === 'success').length;

    let trend = t('dash.quiet');
    if (vorne >= 10) {
        const dp = ((hinten - vorne) / vorne) * 100;
        trend = t('dash.trend_pct', { sign: dp >= 0 ? '↗ +' : '↘ ', pct: de(dp) });
    } else if (hinten > 0) {
        trend = t('dash.trend_recent', { n: de(hinten) });
    }

    return (
        <div className="seite">
            <Head title={t('nav.dashboard')} />
            {kopf}

            <div className="grid grid-cols-2 gap-3 md:grid-cols-3 md:gap-4 min-[1700px]:grid-cols-6">
                <Kennzahl titel={t('dash.runs_hour')} unter={trend}>
                    {de(tot.pushes)}
                </Kennzahl>
                <Kennzahl titel={t('dash.green_rate')} unter={t('dash.green_of', { ok: de(tot.success), n: de(fertig) })} anteil={gruenQ}>
                    {fertig ? <Geteilt wert={gruenQ * 100} stellen={1} einheit=" %" /> : '–'}
                </Kennzahl>
                <Kennzahl titel={t('dash.push_to_start_title')} unter={tot.jobs ? t('dash.p95_ms', { n: de(tot.start_p95) }) : t('dash.no_result')}>
                    {tot.jobs ? <Dauer ms={tot.start_p50} /> : '–'}
                </Kennzahl>
                <Kennzahl titel={t('dash.push_to_result_title')} unter={t('dash.push_to_result')}>
                    {fertig ? <Dauer ms={tot.run_p50} /> : '–'}
                </Kennzahl>
                <Kennzahl titel={t('dash.runner_load')} unter={`${t('dash.n_running', { n: daten.running })} · ${t('dash.n_waiting', { n: daten.queued })}`} anteil={plaetze ? belegt / plaetze : 0}>
                    {belegt}
                    <small className="text-ink-3">/{plaetze}</small>
                </Kennzahl>
                <Kennzahl titel={t('dash.warm_sandboxes')} unter={`${t('dash.n_warm', { n: tot.warm })} · ${t('dash.n_cold', { n: tot.cold })}`} anteil={warmQ}>
                    {tot.warm + tot.cold ? <Geteilt wert={warmQ * 100} stellen={1} einheit=" %" /> : '–'}
                </Kennzahl>
            </div>

            <div className="grid grid-cols-1 gap-4 lg:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]">
                <div className="flex min-w-0 flex-col gap-4">
                    <Panel
                        title={t('dash.branches')}
                        aside={
                            <form role="search" className="relative w-full max-w-64" onSubmit={(e) => e.preventDefault()}>
                                <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-ink-3" aria-hidden="true" />
                                <input
                                    value={filter}
                                    onChange={(e) => setFilter(e.target.value.trim().toLowerCase())}
                                    placeholder={t('dash.filter_placeholder')}
                                    aria-label={t('dash.filter_label')}
                                    autoComplete="off"
                                    className="h-9 w-full rounded-md border border-input bg-paper pr-3 pl-8 text-base text-ink placeholder:text-ink-3 md:text-sm"
                                />
                            </form>
                        }
                    >
                        {sichtbar.length === 0 ? (
                            <p className="px-4 py-6 text-sm text-ink-3">{staende.length ? t('dash.no_match') : t('dash.no_push')}</p>
                        ) : (
                            <div className="overflow-x-auto">
                                <table className="w-full min-w-[36rem] text-sm">
                                    <thead className="text-left text-xs text-ink-3">
                                        <tr className="border-b">
                                            <th scope="col" className="px-4 py-2 font-normal">{t('dash.col_status')}</th>
                                            <th scope="col" className="px-4 py-2 font-normal">{t('dash.col_branch')}</th>
                                            <th scope="col" className="px-4 py-2 font-normal">{t('dash.col_history')}</th>
                                            <th scope="col" className="px-4 py-2 text-right font-normal">{t('dash.col_duration')}</th>
                                            <th scope="col" className="px-4 py-2 text-right font-normal">{t('dash.col_time')}</th>
                                        </tr>
                                    </thead>
                                    <tbody>
                                        {sichtbar.map((s) => {
                                            const aktiv = s.key === gewaehlt?.key;

                                            return (
                                                <tr key={s.key} className={cn('border-b transition-colors last:border-0 hover:bg-paper-3', aktiv && 'bg-signal-soft hover:bg-signal-soft')}>
                                                    <td className="px-4 py-2.5 whitespace-nowrap">
                                                        <span className="inline-flex items-center gap-2 text-xs text-ink-2">
                                                            <Punkt status={s.status} puls={s.status === 'running'} />
                                                            {NAME(s.status)}
                                                        </span>
                                                    </td>
                                                    <td className="w-full max-w-0 px-4 py-2.5">
                                                        <button
                                                            type="button"
                                                            aria-pressed={aktiv}
                                                            onClick={() => setAuswahl(s.key)}
                                                            className="block w-full truncate text-left hover:text-signal"
                                                        >
                                                            <span className="text-ink-3">{s.repo} / </span>
                                                            <span className="font-medium text-ink">{s.ref}</span>
                                                        </button>
                                                    </td>
                                                    <td className="px-4 py-2.5">
                                                        <Verlaufsbalken verlauf={s.verlauf} />
                                                    </td>
                                                    <td className="px-4 py-2.5 text-right font-mono text-xs whitespace-nowrap text-ink-2">{s.dauer ? <Dauer ms={s.dauer} /> : '–'}</td>
                                                    <td className="px-4 py-2.5 text-right font-mono text-xs whitespace-nowrap text-ink-3">{uhr(s.created)}</td>
                                                </tr>
                                            );
                                        })}
                                    </tbody>
                                </table>
                            </div>
                        )}
                    </Panel>

                    <Panel title={t('dash.activity')} aside={<span className="font-mono text-xs text-ink-3">{trend}</span>}>
                        <div className="px-4 pt-4 pb-3">
                            <div className="flex h-28 items-end gap-px" role="img" aria-label={`${t('dash.activity_legend')}: ${t('dash.green_of', { ok: de(tot.success), n: de(fertig) })}`}>
                                {daten.buckets.map((b) => {
                                    const h = (b.pushes / maxB) * 100, rot = b.pushes ? (b.failed / b.pushes) * 100 : 0;

                                    return (
                                        <span
                                            key={b.t}
                                            title={`${uhr(b.t)}: ${b.pushes}`}
                                            className="relative flex-1 overflow-hidden rounded-t-sm bg-ok/80"
                                            style={{ height: `${Math.max(b.pushes ? 4 : 1, h)}%`, opacity: b.pushes ? 1 : 0.25 }}
                                        >
                                            <span className="absolute inset-x-0 top-0 bg-bad" style={{ height: `${rot}%` }} />
                                        </span>
                                    );
                                })}
                            </div>
                            <div className="mt-2 flex justify-between font-mono text-xs text-ink-3">
                                {[0, Math.floor(daten.buckets.length / 3), Math.floor((daten.buckets.length * 2) / 3), daten.buckets.length - 1].map(
                                    (i) => daten.buckets[i] && <span key={i}>{uhr(daten.buckets[i].t)}</span>,
                                )}
                            </div>
                        </div>
                    </Panel>
                </div>

                <div className="flex min-w-0 flex-col gap-4">
                    <Panel title={t('dash.branch')}>
                        {gewaehlt ? (
                            <div className="flex flex-col gap-4 p-4">
                                <div className="min-w-0">
                                    <p className="truncate font-mono text-xs text-ink-3">{gewaehlt.repo}</p>
                                    <h3 className="mt-1 text-xl font-medium break-words text-ink">{gewaehlt.ref}</h3>
                                </div>
                                <div className="flex flex-wrap items-center gap-x-3 gap-y-2 text-sm text-ink-2">
                                    <span className="inline-flex items-center gap-2 rounded-full border px-2.5 py-0.5 text-xs">
                                        <Punkt status={gewaehlt.status} puls={gewaehlt.status === 'running'} />
                                        {NAME(gewaehlt.status)}
                                    </span>
                                    <span className="text-xs">{tr('dash.last', { time: uhr(gewaehlt.created), sha: <span className="font-mono">{gewaehlt.sha.slice(0, 8)}</span> })}</span>
                                </div>
                                <div className="flex items-end justify-between gap-4 rounded-lg border bg-paper p-4">
                                    <div>
                                        <p className="text-xs text-ink-3">{t('dash.green_branch')}</p>
                                        <p className="gross-zahl mt-2 text-3xl">{selFertig.length ? <Geteilt wert={(selGruen / selFertig.length) * 100} einheit=" %" /> : '–'}</p>
                                    </div>
                                    <p className="font-mono text-xs text-ink-3">{selFertig.length ? t('dash.green_branch_count', { ok: selGruen, n: selFertig.length }) : t('dash.no_result')}</p>
                                </div>
                                <Link
                                    href={`/repos/${encodeURIComponent(gewaehlt.repo)}?ref=${encodeURIComponent(gewaehlt.ref)}`}
                                    className="inline-flex h-10 items-center justify-center gap-2 rounded-md bg-signal px-4 text-sm font-medium text-[var(--on-signal)] transition-transform hover:-translate-y-px active:translate-y-0 motion-reduce:hover:translate-y-0"
                                >
                                    {t('dash.to_repo')}
                                    <ArrowRight className="size-4" aria-hidden="true" />
                                </Link>
                            </div>
                        ) : (
                            <p className="px-4 py-6 text-sm text-ink-3">{t('dash.no_push')}</p>
                        )}
                    </Panel>

                    <Panel title={t('dash.queue')} aside={<span className="font-mono text-xs text-ink-3">{t('dash.queue_counts', { landed: tot.landed, open: tot.land_open })}</span>}>
                        <div className="flex items-baseline justify-between gap-4 border-b px-4 py-3">
                            <span className="text-xs text-ink-3">{tot.landed ? t('dash.land_median', { s: de(tot.land_p95 / 1000, 1) }) : t('dash.land')}</span>
                            <span className="gross-zahl text-2xl">{tot.landed ? <Dauer ms={tot.land_p50} /> : '–'}</span>
                        </div>
                        {(daten.landings ?? []).length === 0 ? (
                            <div className="px-4 py-6 text-sm">
                                <p className="text-ink-2">{t('dash.nothing_landed')}</p>
                                <p className="mt-1 font-mono text-xs text-ink-3">{t('dash.queue_hint')}</p>
                            </div>
                        ) : (
                            <ul className="max-h-[26rem] overflow-y-auto" tabIndex={0} aria-label={t('dash.queue')}>
                                {(daten.landings ?? []).map((l) => (
                                    <li key={l.id} className="grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1 border-b px-4 py-3 last:border-0">
                                        <Punkt status={l.status} puls={l.status === 'testing'} />
                                        <span className="truncate text-sm text-ink">{`${l.repo} / ${l.branch}`}</span>
                                        <span className="font-mono text-xs whitespace-nowrap" style={{ color: FARBE[l.status] ?? GRAU }}>
                                            {landingText(l.status)}
                                            {l.fast_forward && l.status === 'landed' ? t('dash.fast_forward') : ''}
                                        </span>
                                        <span />
                                        <span className="col-span-2 truncate font-mono text-xs text-ink-3" title={l.note}>
                                            {`${uhr(l.created)} · ${l.by}${l.note ? ` · ${l.note}` : ''}`}
                                        </span>
                                    </li>
                                ))}
                            </ul>
                        )}
                    </Panel>
                </div>
            </div>
        </div>
    );
}
