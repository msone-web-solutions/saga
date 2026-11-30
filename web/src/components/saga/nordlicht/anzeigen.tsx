import { useEffect, useId, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import { locale, statusText, t } from '@/lib/i18n';
import type { MetricBucket, MetricRun } from '@/types/saga';

/** Dezimaltrenner der gewählten Sprache (Deutsch „,“, Englisch „.“). */
const dezimal = () => (1.5).toLocaleString(locale()).charAt(1);

export const FARBE: Record<string, string> = {
    success: 'var(--ok)', landed: 'var(--ok)', failed: 'var(--bad)', conflict: 'var(--bad)', running: 'var(--run)', testing: 'var(--run)',
    superseded: 'var(--violet)', skipped: 'var(--ink-3)', rejected: 'var(--ink-3)', waiting: 'var(--wait)', queued: 'var(--wait)', canceled: 'var(--ink-3)',
};
/** Kurzname eines Status in der gewählten Sprache (unbekannte Werte unverändert). */
export const NAME = (status: string): string => statusText(status);
export const GRAU = 'var(--ink-3)';

export const de = (n: number, d = 0) => n.toLocaleString(locale(), { minimumFractionDigits: d, maximumFractionDigits: d });
export const uhr = (t: string) => new Date(t).toLocaleTimeString(locale(), { hour: '2-digit', minute: '2-digit' });
export const dauerMs = (r: MetricRun) => (r.finished ? Date.parse(r.finished) - Date.parse(r.created) : 0);

/** Zahl mit gedimmten Nachkommastellen und kleiner Einheit, wie „86,24 %“. */
export function Geteilt({ wert, stellen = 0, einheit }: { wert: number; stellen?: number; einheit?: string }) {
    const s = de(wert, stellen), i = s.lastIndexOf(dezimal());

    return (
        <>
            {i < 0 ? s : s.slice(0, i)}
            {i >= 0 && <span className="nach">{s.slice(i)}</span>}
            {einheit && <small>{einheit}</small>}
        </>
    );
}

export function Dauer({ ms }: { ms: number }) {
    return ms >= 1000 ? <Geteilt wert={ms / 1000} stellen={1} einheit="s" /> : <Geteilt wert={ms} einheit="ms" />;
}

/** Halbkreis mit Skala, leuchtendem Bogen und Spitze. */
export function Halbbogen({ wert, max, farbe, children, hoehe = 160 }: { wert: number; max: number; farbe: string; children?: ReactNode; hoehe?: number }) {
    const id = useId().replace(/:/g, '');
    const p = Math.max(0, Math.min(1, max > 0 ? wert / max : 0)), r = 104, cx = 150, cy = 150;
    const pt = (q: number, rr = r): [number, number] => [cx + rr * Math.cos(Math.PI + q * Math.PI), cy + rr * Math.sin(Math.PI + q * Math.PI)];
    const [ex, ey] = pt(p);

    return (
        <svg viewBox={`0 0 300 ${hoehe}`} aria-hidden="true">
            <defs>
                <linearGradient id={id} x1="0" x2="1">
                    <stop offset="0" stopColor="#0f4d3c" stopOpacity=".15" />
                    <stop offset="1" stopColor={farbe} />
                </linearGradient>
            </defs>
            {Array.from({ length: 41 }, (_, i) => {
                const [a, b] = pt(i / 40, r + 14), [c, d] = pt(i / 40, r + (i % 5 ? 19 : 24));

                return <line key={i} x1={a} y1={b} x2={c} y2={d} stroke={`rgba(160,255,225,${i / 40 <= p ? 0.55 : 0.12})`} strokeWidth="1" />;
            })}
            <path d={`M ${cx - r} ${cy} A ${r} ${r} 0 0 1 ${cx + r} ${cy}`} fill="none" stroke="rgba(150,255,220,.07)" strokeWidth="18" strokeLinecap="round" />
            {p > 0 && (
                <path d={`M ${cx - r} ${cy} A ${r} ${r} 0 0 1 ${ex} ${ey}`} fill="none" stroke={`url(#${id})`} strokeWidth="18" strokeLinecap="round" style={{ filter: `drop-shadow(0 0 10px ${farbe})` }} />
            )}
            <circle cx={ex} cy={ey} r="5" fill="#fff" style={{ filter: `drop-shadow(0 0 8px ${farbe})` }} />
            {children}
        </svg>
    );
}

export function BogenText({ y = 146, gross = 34, children }: { y?: number; gross?: number; children: ReactNode }) {
    return (
        <text x="150" y={y} textAnchor="middle" fill="#e8fff8" fontFamily="Sora" fontWeight="300" fontSize={gross} letterSpacing="-1">
            {children}
        </text>
    );
}

export function Einheit({ children }: { children: ReactNode }) {
    return (
        <tspan fill={GRAU} fontSize="16">
            {children}
        </tspan>
    );
}

function useGroesse<T extends Element>(): [React.RefObject<T | null>, { w: number; h: number }] {
    const ref = useRef<T>(null);
    const [g, setG] = useState({ w: 0, h: 0 });

    useEffect(() => {
        const el = ref.current;
        if (!el) {
            return;
        }
        const ro = new ResizeObserver(([e]) => setG({ w: Math.round(e.contentRect.width), h: Math.round(e.contentRect.height) }));
        ro.observe(el);

        return () => ro.disconnect();
    }, []);

    return [ref, g];
}

function glatt(punkte: [number, number][]): string {
    if (punkte.length < 2) {
        return '';
    }
    let d = `M ${punkte[0][0]} ${punkte[0][1]}`;
    for (let i = 0; i < punkte.length - 1; i++) {
        const [x0, y0] = punkte[Math.max(0, i - 1)], [x1, y1] = punkte[i], [x2, y2] = punkte[i + 1], [x3, y3] = punkte[Math.min(punkte.length - 1, i + 2)];
        d += ` C ${x1 + (x2 - x0) / 6} ${y1 + (y2 - y0) / 6}, ${x2 - (x3 - x1) / 6} ${y2 - (y3 - y1) / 6}, ${x2} ${y2}`;
    }

    return d;
}

/** Push bis Ergebnis über die Zeit (Linie mit Fläche), dahinter die Menge der Läufe. */
export function Verlauf({ buckets }: { buckets: MetricBucket[] }) {
    const [ref, { w, h }] = useGroesse<HTMLDivElement>();
    const id = useId().replace(/:/g, '');
    const n = buckets.length;
    const max = Math.max(1000, ...buckets.map((b) => b.run_p50)), maxM = Math.max(1, ...buckets.map((b) => b.pushes));
    const x = (i: number) => 44 + (i / Math.max(1, n - 1)) * (w - 54);
    const y = (v: number) => 8 + (h - 30) * (1 - v / max);
    const ym = (v: number) => 8 + (h - 30) * (1 - v / maxM);
    const linie: [number, number][] = [];
    let letzte: number | null = null;
    buckets.forEach((b, i) => {
        if (b.run_p50 > 0) {
            letzte = b.run_p50;
        }
        if (letzte !== null) {
            linie.push([x(i), y(letzte)]);
        }
    });

    return (
        <div ref={ref} className="verlauf-flaeche">
            {w > 10 && n > 1 && (
                <svg width={w} height={h} role="img" aria-label={t('dash.chart_label', { n, s: de(max / 1000, 1) })}>
                    <defs>
                        <linearGradient id={id} x1="0" x2="0" y1="0" y2="1">
                            <stop offset="0" stopColor="#3dffb0" stopOpacity=".28" />
                            <stop offset="1" stopColor="#3dffb0" stopOpacity="0" />
                        </linearGradient>
                    </defs>
                    {[0, 1, 2, 3, 4].map((i) => {
                        const yy = 8 + ((h - 30) * i) / 4;

                        return (
                            <g key={i}>
                                <line x1="44" x2={w - 10} y1={yy} y2={yy} stroke="rgba(150,255,220,.06)" strokeDasharray="2 5" />
                                <text x="38" y={yy + 3} textAnchor="end" fill={GRAU} fontFamily="JetBrains Mono" fontSize="9">{`${de((max * (1 - i / 4)) / 1000, 1)}s`}</text>
                            </g>
                        );
                    })}
                    <path d={glatt(buckets.map((b, i) => [x(i), ym(b.pushes)]))} fill="none" stroke="rgba(160,200,190,.35)" strokeWidth="1.2" />
                    {linie.length > 1 && (
                        <>
                            <path d={`${glatt(linie)} L ${linie[linie.length - 1][0]} ${h - 22} L ${linie[0][0]} ${h - 22} Z`} fill={`url(#${id})`} />
                            <path d={glatt(linie)} fill="none" stroke="#3dffb0" strokeWidth="2.2" style={{ filter: 'drop-shadow(0 0 6px #3dffb0)' }} />
                        </>
                    )}
                    <text x="44" y={h - 6} fill={GRAU} fontFamily="JetBrains Mono" fontSize="9">{uhr(buckets[0].t)}</text>
                    <text x={w - 10} y={h - 6} textAnchor="end" fill={GRAU} fontFamily="JetBrains Mono" fontSize="9">{t('dash.now')}</text>
                </svg>
            )}
        </div>
    );
}

/** Je Lauf eine Punktsäule: Höhe = Dauer, Farbe = Ergebnis. */
export function Punktmatrix({ runs }: { runs: MetricRun[] }) {
    const reihe = runs.slice(0, 26).reverse(), pw = 170, ph = 54;
    const maxD = Math.max(1, ...reihe.map(dauerMs));

    return (
        <svg className="punkte" viewBox={`0 0 ${pw} ${ph}`} preserveAspectRatio="none" aria-hidden="true">
            {reihe.flatMap((r, i) => {
                const d = dauerMs(r) || maxD * 0.3, an = Math.max(1, Math.round((d / maxD) * 7));

                return Array.from({ length: 7 }, (_, j) => (
                    <circle key={`${r.id}-${j}`} cx={4 + (i * (pw - 8)) / 25} cy={ph - 4 - j * 7.2} r="1.7" fill={j < an ? (FARBE[r.status] ?? GRAU) : 'rgba(150,255,220,.10)'} />
                ));
            })}
        </svg>
    );
}
