import { useEffect, useImperativeHandle, useRef, useState } from 'react';
import type { Ref } from 'react';
import { t } from '@/lib/i18n';
import { de, FARBE, GRAU, NAME } from './anzeigen';
import { Kern, KERN_X } from './kern';

export type Stand = {
    key: string;
    repo: string;
    ref: string;
    sha: string;
    status: string;
    created: string;
    verlauf: string[];
    dauer: number;
};

export type BuehneApi = {
    /** Lässt einen Lichtpuls vom Kern zum Branch laufen. */
    puls: (key: string, farbe: string) => void;
    schub: () => void;
    zustand: (quote: number, laufend: number) => void;
};

type Licht = { punkt: SVGCircleElement; pfad: SVGPathElement; start: number; laenge: number; key: string };

export function Buehne({ staende, auswahl, filter, laufend, wartet, info, onWahl, api }: {
    staende: Stand[];
    auswahl: string | null;
    filter: string;
    laufend: number;
    wartet: number;
    info: string;
    onWahl: (key: string) => void;
    api: Ref<BuehneApi>;
}) {
    const rahmen = useRef<HTMLElement>(null);
    const canvas = useRef<HTMLCanvasElement>(null);
    const faecher = useRef<SVGSVGElement>(null);
    const kern = useRef<Kern | null>(null);
    const lichter = useRef<Licht[]>([]);
    const [{ w, h }, setGroesse] = useState({ w: 0, h: 0 });

    useEffect(() => {
        const k = new Kern(canvas.current!);
        kern.current = k;
        const ro = new ResizeObserver(([e]) => {
            const g = { w: Math.round(e.contentRect.width), h: Math.round(e.contentRect.height) };
            k.groesse(g.w, g.h);
            setGroesse(g);
        });
        ro.observe(rahmen.current!);

        // Pulse laufen im selben Takt wie der Kern, außerhalb von React.
        let raf = 0;
        const takt = () => {
            const jetzt = performance.now() / 1000;
            lichter.current = lichter.current.filter((l) => {
                const p = (jetzt - l.start) / 1.1;
                if (p >= 1 || !l.pfad.isConnected) {
                    l.punkt.remove();
                    const el = rahmen.current?.querySelector(`[data-key="${CSS.escape(l.key)}"]`);
                    el?.classList.remove('blitz');
                    void (el as HTMLElement | undefined)?.offsetWidth;
                    el?.classList.add('blitz');

                    return false;
                }
                const e = 1 - Math.pow(1 - p, 3), pt = l.pfad.getPointAtLength(e * l.laenge);
                l.punkt.setAttribute('cx', String(pt.x));
                l.punkt.setAttribute('cy', String(pt.y));
                l.punkt.setAttribute('opacity', String(p < 0.85 ? 1 : (1 - p) / 0.15));

                return true;
            });
            raf = requestAnimationFrame(takt);
        };
        raf = requestAnimationFrame(takt);

        return () => {
            cancelAnimationFrame(raf);
            ro.disconnect();
            k.entsorgen();
            kern.current = null;
        };
    }, []);

    useImperativeHandle(api, () => ({
        puls(key, farbe) {
            if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
                return;
            }
            const pfad = faecher.current?.querySelector<SVGPathElement>(`path[data-key="${CSS.escape(key)}"]`);
            if (!pfad || !faecher.current) {
                return;
            }
            const punkt = document.createElementNS('http://www.w3.org/2000/svg', 'circle');
            punkt.setAttribute('r', '3.2');
            punkt.setAttribute('fill', farbe);
            punkt.style.filter = `drop-shadow(0 0 8px ${farbe}) drop-shadow(0 0 3px #fff)`;
            faecher.current.appendChild(punkt);
            lichter.current.push({ punkt, pfad, start: performance.now() / 1000, laenge: pfad.getTotalLength(), key });
        },
        schub: () => kern.current?.schub(),
        zustand: (q, l) => kern.current?.zustand(q, l),
    }), []);

    const cx = w * KERN_X, cy = h * 0.5, n = staende.length;
    const spreiz = (Math.min(60, 14 + n * 3.2) * Math.PI) / 180;
    const R = Math.max(80, Math.min((h * 0.42) / Math.sin(spreiz), w - cx - 300, w * 0.48));
    const lage = staende.map((s, i) => {
        const a = n === 1 ? 0 : -spreiz + (2 * spreiz * i) / (n - 1);

        return { s, nx: cx + R * Math.cos(a), ny: cy + R * Math.sin(a) };
    });
    const passt = (s: Stand) => !filter || `${s.repo} ${s.ref}`.toLowerCase().includes(filter);

    return (
        <section ref={rahmen} className="buehne" aria-label={t('dash.stage_label')}>
            <canvas ref={canvas} />
            <svg ref={faecher} className="faecher" aria-hidden="true">
                {w > 0 && (
                    <path
                        d={`M ${cx + R * Math.cos(-spreiz - 0.05)} ${cy + R * Math.sin(-spreiz - 0.05)} A ${R} ${R} 0 0 1 ${cx + R * Math.cos(spreiz + 0.05)} ${cy + R * Math.sin(spreiz + 0.05)}`}
                        fill="none"
                        stroke="rgba(140,255,220,.10)"
                    />
                )}
                {w > 0 && lage.map(({ s, nx, ny }) => {
                    const f = FARBE[s.status] ?? GRAU, sel = auswahl === s.key, aus = !passt(s);

                    return (
                        <g key={s.key}>
                            <path
                                data-key={s.key}
                                d={`M ${cx} ${cy} C ${cx + R * 0.42} ${cy}, ${nx - R * 0.42} ${ny}, ${nx} ${ny}`}
                                fill="none"
                                stroke={f}
                                strokeOpacity={aus ? 0.04 : sel ? 0.9 : 0.32}
                                strokeWidth={sel ? 1.6 : 1}
                            />
                            <circle cx={nx} cy={ny} r={sel ? 5 : 3.6} fill={f} opacity={aus ? 0.2 : 1} style={{ filter: `drop-shadow(0 0 6px ${f})` }} />
                        </g>
                    );
                })}
            </svg>
            <div className="kopfzeile">
                <span>
                    Saga <b>{'//'}</b> {t('dash.core')}
                </span>
                <span>{info}</span>
            </div>
            <div className="kern-text" style={{ left: cx, top: cy + Math.min(h * 0.33, 190) }}>
                <div className="gross zahl">
                    {de(laufend)}
                    {wartet > 0 && <small>{t('dash.plus_waiting', { n: de(wartet) })}</small>}
                </div>
                <div className="unter">{t('dash.running_now')}</div>
            </div>
            {w > 0 && lage.map(({ s, nx, ny }) => (
                <button
                    key={s.key}
                    type="button"
                    data-key={s.key}
                    className={`knoten${auswahl === s.key ? ' aktiv' : ''}`}
                    style={{ left: nx + 10, top: ny, opacity: passt(s) ? 1 : 0.2 }}
                    onClick={() => onWahl(s.key)}
                    aria-pressed={auswahl === s.key}
                    aria-label={`${s.repo} ${s.ref}: ${NAME(s.status)}`}
                >
                    <b>
                        <span className="repo">{s.repo} / </span>
                        {s.ref}
                    </b>
                    <span className="zeile">
                        <span className="chip">{NAME(s.status)}</span>
                        <span className="balken">
                            {s.verlauf.map((v, i) => (
                                <i key={i} style={{ background: FARBE[v] ?? GRAU, opacity: 1 }} />
                            ))}
                        </span>
                        {s.dauer > 0 && <span>{s.dauer >= 1000 ? `${de(s.dauer / 1000, 1)} s` : `${s.dauer} ms`}</span>}
                    </span>
                </button>
            ))}
        </section>
    );
}
