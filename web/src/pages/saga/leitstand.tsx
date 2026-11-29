import '@/css/nordlicht.css';
import { Head, Link } from '@inertiajs/react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { BogenText, Dauer, de, Einheit, FARBE, GRAU, Geteilt, Halbbogen, NAME, Punktmatrix, uhr, Verlauf } from '@/components/saga/nordlicht/anzeigen';
import { Buehne } from '@/components/saga/nordlicht/buehne';
import type { BuehneApi, Stand } from '@/components/saga/nordlicht/buehne';
import { landingText, locale, t, tr } from '@/lib/i18n';
import type { MetricRun, Metrics } from '@/types/saga';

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

function Icon({ d }: { d: string }) {
    return (
        <span className="icon" aria-hidden="true">
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                <path d={d} />
            </svg>
        </span>
    );
}

function BogenKarte({ titel, info, wert, max, farbe, children }: { titel: string; info: string[]; wert: number; max: number; farbe: string; children: React.ReactNode }) {
    return (
        <article className="karte bogen">
            <div className="titel">{titel}</div>
            <div className="info">
                {info.map((i) => (
                    <span key={i}>{i}</span>
                ))}
            </div>
            <Halbbogen wert={wert} max={max} farbe={farbe}>
                <BogenText>{children}</BogenText>
            </Halbbogen>
        </article>
    );
}

export default function Leitstand({ metrics }: { down: boolean; metrics?: Metrics }) {
    const { daten, live } = useLeitstand(metrics);
    const [auswahl, setAuswahl] = useState<string | null>(null);
    const [filter, setFilter] = useState('');
    const [jetzt, setJetzt] = useState(() => new Date());
    const buehne = useRef<BuehneApi>(null);
    const gesehen = useRef<Map<string, string> | null>(null);

    useEffect(() => {
        const iv = window.setInterval(() => setJetzt(new Date()), 1000);

        return () => window.clearInterval(iv);
    }, []);

    // Die 18 zuletzt aktiven Branches, nach Name geordnet; je Branch die letzten Läufe.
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
            })
            .sort((a, b) => a.repo.localeCompare(b.repo) || a.ref.localeCompare(b.ref, undefined, { numeric: true }));

        return { staende, laeufe };
    }, [daten]);

    const gewaehlt = staende.find((s) => s.key === auswahl)
        ?? staende.find((s) => s.status === 'running')
        ?? staende.find((s) => s.status === 'failed')
        ?? staende[0];

    // Neue Läufe und Statuswechsel als Lichtpulse; Farbe und Tempo des Kerns.
    useEffect(() => {
        if (!daten) {
            return;
        }
        const tot = daten.totals, fertig = tot.success + tot.failed;
        buehne.current?.zustand(fertig ? tot.success / fertig : 1, daten.running);
        const vorher = gesehen.current;
        const neu = new Map<string, string>();
        for (const r of daten.recent) {
            neu.set(r.id, r.status);
            if (!vorher) {
                continue; // erster Stand: nichts nachspielen
            }
            const k = `${r.repo}/${r.ref}`, alt = vorher.get(r.id);
            if (alt === undefined) {
                buehne.current?.puls(k, '#e8fff8');
                buehne.current?.schub();
            } else if (alt !== r.status) {
                buehne.current?.puls(k, FARBE[r.status] ?? GRAU);
            }
        }
        gesehen.current = neu;
    }, [daten]);

    if (!daten) {
        return (
            <div className="nl">
                <Head title={t('nav.dashboard')} />
                <div className="leer">
                    <p className="hud">{t('dash.hud')}</p>
                    <h1>{t('dash.down')}</h1>
                    <p>{tr('dash.down_text', { cmd: <code>./dienste.sh installieren</code> })}</p>
                </div>
            </div>
        );
    }

    const tot = daten.totals, fertig = tot.success + tot.failed;
    const plaetze = daten.runners.reduce((n, r) => n + r.slots, 0), belegt = daten.runners.reduce((n, r) => n + r.busy, 0);
    const warmQ = tot.warm + tot.cold ? (tot.warm / (tot.warm + tot.cold)) * 100 : 0;
    const gruenQ = fertig ? (tot.success / fertig) * 100 : 0;
    const halb = daten.buckets.length / 2;
    const vorne = daten.buckets.slice(0, halb).reduce((n, b) => n + b.pushes, 0), hinten = daten.buckets.slice(halb).reduce((n, b) => n + b.pushes, 0);
    const maxB = Math.max(1, ...daten.buckets.map((b) => b.pushes));
    const selRuns = gewaehlt ? laeufe.get(gewaehlt.key) ?? [] : [];
    const selFertig = selRuns.filter((r) => r.status === 'success' || r.status === 'failed');
    const selGruen = selFertig.filter((r) => r.status === 'success').length;
    const selQ = selFertig.length ? (selGruen / selFertig.length) * 100 : 0;

    let trend = t('dash.quiet'), trendRunter = false;
    if (vorne >= 10) {
        const dp = ((hinten - vorne) / vorne) * 100;
        trend = t('dash.trend_pct', { sign: dp >= 0 ? '↗ +' : '↘ ', pct: de(dp) });
        trendRunter = dp < 0;
    } else if (hinten > 0) {
        trend = t('dash.trend_recent', { n: de(hinten) });
    }

    return (
        <div className="nl">
            <Head title={t('nav.dashboard')} />
            <div className="app">
                <header className="kopf">
                    <div className="marke">
                        <img src="/saga-icon.svg" alt="" />
                        Saga
                    </div>
                    <nav className="reiter" aria-label={t('nav.sections')}>
                        <Link href="/dashboard" aria-current="page">{t('nav.dashboard')}</Link>
                        <Link href="/repos">{t('nav.repos')}</Link>
                        <Link href="/runs">{t('nav.pipelines')}</Link>
                    </nav>
                    <div className="rechts">
                        <span className={`live${live ? '' : ' aus'}`} role="status">
                            <i />
                            <span>{live ? t('dash.live') : t('dash.offline')}</span>
                        </span>
                        <span className="uhr">{jetzt.toLocaleTimeString(locale())}</span>
                    </div>
                </header>

                <main className="raster">
                    <section className="links">
                        <article className="karte">
                            <div className="titel">
                                {t('dash.runs_hour')}
                                <Icon d="M4 20V10M10 20V4M16 20v-7M22 20H2" />
                            </div>
                            <h1 className="gross zahl">
                                <Geteilt wert={tot.pushes} einheit={t('dash.run_unit', { n: tot.pushes })} />
                            </h1>
                            <div className={`trend${trendRunter ? ' runter' : ''}`}>{trend}</div>
                            <div className="saeulen" aria-hidden="true">
                                {daten.buckets.map((b) => (
                                    <span key={b.t} style={{ height: `${Math.max(2, (b.pushes / maxB) * 100)}%` }} title={`${uhr(b.t)}: ${b.pushes}`} />
                                ))}
                            </div>
                            <div className="achse">
                                {[0, 20, 40, 59].map((i) => daten.buckets[i] && <span key={i}>{uhr(daten.buckets[i].t)}</span>)}
                            </div>
                        </article>
                        <article className="karte tacho">
                            <div className="titel">
                                {t('dash.green_rate')}
                                <Icon d="M20 6 9 17l-5-5" />
                            </div>
                            <Halbbogen wert={gruenQ} max={100} farbe={gruenQ > 85 ? '#3dffb0' : gruenQ > 60 ? '#ffbd59' : '#ff5d72'} hoehe={190}>
                                <BogenText y={138} gross={40}>
                                    {fertig ? de(gruenQ, 1) : '–'}
                                    <Einheit>%</Einheit>
                                </BogenText>
                                <text x="150" y="176" textAnchor="middle" fill={GRAU} fontFamily="JetBrains Mono" fontSize="10.5">
                                    {t('dash.green_of', { ok: de(tot.success), n: de(fertig) })}
                                </text>
                            </Halbbogen>
                        </article>
                    </section>

                    <Buehne
                        api={buehne}
                        staende={staende}
                        auswahl={gewaehlt?.key ?? null}
                        filter={filter}
                        laufend={daten.running}
                        wartet={daten.queued}
                        info={t('dash.stage_info', { n: staende.length, busy: belegt, slots: plaetze })}
                        onWahl={setAuswahl}
                    />

                    <aside className="karte rechts-spalte">
                        <div className="titel">
                            {t('dash.branch')}
                            <Icon d="M6 8.5v7M18 10.5c0 4-6 3-11 6M6 3.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5ZM6 15.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5ZM18 5.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5Z" />
                        </div>
                        {gewaehlt ? (
                            <>
                                <h2 className="branch-name">
                                    <span className="repo">{gewaehlt.repo}</span>
                                    {gewaehlt.ref}
                                </h2>
                                <div className="zeile-info">
                                    <span className="status" style={{ color: FARBE[gewaehlt.status] ?? GRAU }}>
                                        {NAME(gewaehlt.status)}
                                    </span>
                                    <span>{tr('dash.last', { time: uhr(gewaehlt.created), sha: <span className="mono">{gewaehlt.sha.slice(0, 8)}</span> })}</span>
                                    <Link href={`/repos/${encodeURIComponent(gewaehlt.repo)}?ref=${encodeURIComponent(gewaehlt.ref)}`}>{t('dash.to_repo')}</Link>
                                </div>
                                <div className={`quote${selQ >= 80 ? ' gut' : ''}`}>
                                    <div className="lbl">
                                        <span>{t('dash.green_branch')}</span>
                                        <span className="mono">{selFertig.length ? t('dash.green_branch_count', { ok: selGruen, n: selFertig.length }) : t('dash.no_result')}</span>
                                    </div>
                                    <div className="gross zahl">{selFertig.length ? <Geteilt wert={selQ} einheit="%" /> : '–'}</div>
                                    <Punktmatrix runs={selRuns} />
                                </div>
                            </>
                        ) : (
                            <h2 className="branch-name">{t('dash.no_push')}</h2>
                        )}
                        <div className="kacheln">
                            <div className="kachel">
                                <div className="zahl">{tot.jobs ? <Dauer ms={tot.start_p50} /> : '–'}</div>
                                <div>{t('dash.push_to_start')}</div>
                            </div>
                            <div className="kachel">
                                <div className="zahl">{fertig ? <Dauer ms={tot.run_p50} /> : '–'}</div>
                                <div>{t('dash.push_to_result')}</div>
                            </div>
                            <div className="kachel">
                                <div className="zahl">{tot.landed ? <Dauer ms={tot.land_p50} /> : '–'}</div>
                                <div>{tot.landed ? t('dash.land_median', { s: de(tot.land_p95 / 1000, 1) }) : t('dash.land')}</div>
                            </div>
                            <div className="kachel">
                                <div className="zahl">
                                    <Geteilt wert={daten.queued} einheit={t('dash.job_unit', { n: daten.queued })} />
                                </div>
                                <div>{t('dash.waiting_slots', { busy: belegt, slots: plaetze })}</div>
                            </div>
                        </div>
                        <div className="queue">
                            <h3>
                                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
                                    <path d="M6 8.5v7M8.5 18h7M6 8.5c0 5 12 3 12 7M6 3.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5ZM6 15.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5ZM18 15.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5Z" />
                                </svg>
                                {t('dash.queue')}
                                <span className="mono">{t('dash.queue_counts', { landed: tot.landed, open: tot.land_open })}</span>
                            </h3>
                            {(daten.landings ?? []).length === 0 && (
                                <div className="landung">
                                    <i style={{ background: GRAU }} />
                                    <b>{t('dash.nothing_landed')}</b>
                                    <span />
                                    <small>{t('dash.queue_hint')}</small>
                                </div>
                            )}
                            {(daten.landings ?? []).map((l) => (
                                <div key={l.id} className="landung">
                                    <i style={{ background: FARBE[l.status], boxShadow: `0 0 8px ${FARBE[l.status]}` }} />
                                    <b>{`${l.repo} / ${l.branch}`}</b>
                                    <span style={{ color: FARBE[l.status] }}>
                                        {landingText(l.status)}
                                        {l.fast_forward && l.status === 'landed' ? t('dash.fast_forward') : ''}
                                    </span>
                                    <small title={l.note}>{`${uhr(l.created)} · ${l.by}${l.note ? ` · ${l.note}` : ''}`}</small>
                                </div>
                            ))}
                        </div>
                        <form className="suche" role="search" onSubmit={(e) => e.preventDefault()}>
                            <input
                                value={filter}
                                onChange={(e) => setFilter(e.target.value.trim().toLowerCase())}
                                placeholder={t('dash.filter_placeholder')}
                                aria-label={t('dash.filter_label')}
                                autoComplete="off"
                            />
                            <button type="submit" aria-label={t('dash.filter')}>
                                <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" aria-hidden="true">
                                    <path d="M5 12h14M13 6l6 6-6 6" />
                                </svg>
                            </button>
                        </form>
                    </aside>

                    <section className="unten">
                        <BogenKarte titel={t('dash.runner_load')} info={[t('dash.n_running', { n: daten.running }), t('dash.n_waiting', { n: daten.queued })]} wert={belegt} max={Math.max(1, plaetze)} farbe="#4be3ff">
                            {belegt}
                            <Einheit>/{plaetze}</Einheit>
                        </BogenKarte>
                        <BogenKarte titel={t('dash.warm_sandboxes')} info={[t('dash.n_warm', { n: tot.warm }), t('dash.n_cold', { n: tot.cold })]} wert={warmQ} max={100} farbe="#3dffb0">
                            {de(warmQ, 1)}
                            <Einheit>%</Einheit>
                        </BogenKarte>
                        <BogenKarte
                            titel={t('dash.push_to_start_title')}
                            info={[t('dash.p95_ms', { n: de(tot.start_p95) })]}
                            wert={Math.min(tot.start_p50, 2000)}
                            max={2000}
                            farbe={tot.start_p50 > 1000 ? '#ffbd59' : '#3dffb0'}
                        >
                            {tot.jobs ? de(tot.start_p50) : '–'}
                            <Einheit>ms</Einheit>
                        </BogenKarte>
                        <article className="karte verlauf">
                            <div className="titel">
                                {t('dash.push_to_result_title')}
                                <Icon d="M12 7v5l3 2M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18Z" />
                            </div>
                            <div className="gross zahl">{fertig ? <Dauer ms={tot.run_p50} /> : '–'}</div>
                            <Verlauf buckets={daten.buckets} />
                        </article>
                    </section>
                </main>
            </div>
        </div>
    );
}
