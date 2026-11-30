import { locale, statusText } from '@/lib/i18n';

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
