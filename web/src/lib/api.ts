import { geteilt, NichtAngemeldet, NichtErreichbar, NichtGefunden } from '@/lib/inertia';

async function antwort(pfad: string, init: RequestInit = {}): Promise<Response> {
    let r: Response;
    try {
        r = await fetch(pfad, {
            credentials: 'same-origin',
            ...init,
            headers: { Accept: 'application/json', 'X-Saga-CSRF': geteilt().csrf, ...(init.headers ?? {}) },
        });
    } catch {
        throw new NichtErreichbar('Saga ist nicht erreichbar.');
    }
    if (r.status === 401) {
        throw new NichtAngemeldet();
    }
    if (r.status === 404) {
        throw new NichtGefunden();
    }
    if (!r.ok) {
        throw new NichtErreichbar(`Saga antwortet mit ${r.status}.`);
    }

    return r;
}

export async function json<T = unknown>(pfad: string): Promise<T> {
    return (await antwort(pfad)).json() as Promise<T>;
}

export async function text(pfad: string): Promise<string> {
    return (await antwort(pfad)).text();
}

/** Schreibende Aufrufe der Anmeldung: liefert Status und JSON (auch bei Fehlern). */
export async function senden<T = Record<string, unknown>>(pfad: string, daten?: unknown, methode = 'POST'): Promise<{ ok: boolean; status: number; daten: T }> {
    const r = await fetch(pfad, {
        method: methode,
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json', Accept: 'application/json', 'X-Saga-CSRF': geteilt().csrf },
        body: daten === undefined ? undefined : JSON.stringify(daten),
    });
    let d = {} as T;
    const roh = await r.text();
    try {
        d = (roh ? JSON.parse(roh) : {}) as T;
    } catch {
        d = { fehler: roh.trim() } as T; // Klartext-Fehler des Servers
    }

    return { ok: r.ok, status: r.status, daten: d };
}

export const q = encodeURIComponent;
