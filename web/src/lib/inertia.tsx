/**
 * Kleiner Ersatz für @inertiajs/react: Die Seiten stammen aus der früheren
 * Laravel-Oberfläche und benutzen Link, Head, router und usePage. Hier holt
 * ein Lader je Route die Props direkt aus der Saga-API (gleicher Ursprung,
 * Sitzungs-Cookie). Der Vite-Alias '@inertiajs/react' zeigt auf diese Datei.
 */
import type { AnchorHTMLAttributes, ComponentType, MouseEvent, ReactNode } from 'react';
import { createElement, useEffect, useSyncExternalStore } from 'react';
import type { User } from '@/types/auth';

export type Props = Record<string, unknown>;

export type InertiaLinkProps = Omit<AnchorHTMLAttributes<HTMLElement>, 'href'> & {
    href: string | { url: string };
    method?: 'get' | 'post';
    as?: string;
    prefetch?: boolean;
    preserveScroll?: boolean;
    children?: ReactNode;
};

type Shared = { name: string; auth: { user: User | null }; sidebarOpen: boolean; csrf: string };

export type Seite = {
    component: string;
    url: string;
    props: Props & Shared;
    laedt: boolean;
};

export type Route = {
    muster: RegExp;
    component: string;
    seite: ComponentType<Props>;
    layout?: ComponentType<{ children: ReactNode }> | null;
    lader: (p: { params: string[]; query: URLSearchParams }) => Promise<Props>;
    oeffentlich?: boolean;
};

/** Antwortet die API mit 401, geht es zur Anmeldung. */
export class NichtAngemeldet extends Error {}
/** Saga nicht erreichbar oder Fehler: Seiten zeigen ihren „down“-Zustand. */
export class NichtErreichbar extends Error {}
export class NichtGefunden extends Error {}

/** Alte deutsche Seitenadressen leiten auf die englischen um (Suche und #-Fragment bleiben erhalten). */
const ALIASE: Record<string, string> = { '/anmelden': '/login', '/einrichten': '/setup', '/konto': '/account' };

let routen: Route[] = [];
let shared: Shared = { name: 'Saga', auth: { user: null }, sidebarOpen: true, csrf: '' };
let seite: Seite = { component: '', url: '', props: { ...shared }, laedt: true };
const hoerer = new Set<() => void>();
let lauf = 0;

function setzen(s: Seite) {
    seite = s;
    hoerer.forEach((h) => h());
}

export function teileSetzen(t: Partial<Shared>) {
    shared = { ...shared, ...t };
    setzen({ ...seite, props: { ...seite.props, ...shared } });
}

export function geteilt(): Shared {
    return shared;
}

function finde(url: URL): { r: Route; params: string[] } | null {
    for (const r of routen) {
        const m = r.muster.exec(url.pathname);
        if (m) {
            return { r, params: m.slice(1).map(decodeURIComponent) };
        }
    }

    return null;
}

async function laden(href: string, opts: { ersetzen?: boolean; push?: boolean; behalten?: boolean } = {}) {
    const url = new URL(href, window.location.origin);
    if (ALIASE[url.pathname]) {
        url.pathname = ALIASE[url.pathname];
        if (!opts.push) {
            opts = { ...opts, ersetzen: true };
        }
    }
    const treffer = finde(url);
    const id = ++lauf;
    if (!treffer) {
        setzen({ component: 'nicht-gefunden', url: url.pathname + url.search, props: { ...shared }, laedt: false });
        return;
    }
    const { r, params } = treffer;
    if (!r.oeffentlich && !shared.auth.user) {
        const ziel = url.pathname + url.search;
        await laden(`/login?next=${encodeURIComponent(ziel)}`, { ersetzen: true });
        return;
    }
    if (opts.push) {
        history.pushState({}, '', url);
    } else if (opts.ersetzen) {
        history.replaceState({}, '', url);
    }
    if (!opts.behalten) {
        setzen({ ...seite, laedt: true });
    }
    let props: Props;
    try {
        props = { down: false, ...(await r.lader({ params, query: url.searchParams })) };
    } catch (e) {
        if (e instanceof NichtAngemeldet) {
            teileSetzen({ auth: { user: null } });
            await laden(`/login?next=${encodeURIComponent(url.pathname + url.search)}`, { ersetzen: true });
            return;
        }
        if (e instanceof NichtGefunden) {
            if (id === lauf) setzen({ component: 'nicht-gefunden', url: url.pathname, props: { ...shared }, laedt: false });
            return;
        }
        props = { down: true };
    }
    if (id !== lauf) {
        return; // eine neuere Navigation hat übernommen
    }
    const alt = opts.behalten && seite.component === r.component ? seite.props : {};
    setzen({
        component: r.component,
        url: url.pathname + url.search,
        props: { ...alt, ...props, ...shared, stream: window.location.origin },
        laedt: false,
    });
    if (opts.push && !opts.behalten) {
        window.scrollTo(0, 0);
    }
}

export const router = {
    visit(href: string, o: { preserveScroll?: boolean; replace?: boolean } = {}) {
        void laden(href, o.replace ? { ersetzen: true } : { push: true });
    },
    get(href: string, _data: Props = {}, o: { preserveScroll?: boolean } = {}) {
        void laden(href, { push: true, behalten: o.preserveScroll });
    },
    reload(_o: { only?: string[] } = {}) {
        void laden(window.location.pathname + window.location.search, { behalten: true });
    },
    flushAll() {},
};

export function usePage(): Seite {
    return useSyncExternalStore(
        (h) => {
            hoerer.add(h);
            return () => hoerer.delete(h);
        },
        () => seite,
    );
}

export function hrefText(h: InertiaLinkProps['href']): string {
    return typeof h === 'string' ? h : h.url;
}

export function Link({ href, method, as, prefetch: _p, preserveScroll: _ps, onClick, children, ...rest }: InertiaLinkProps) {
    const ziel = hrefText(href);
    const klick = (e: MouseEvent<HTMLElement>) => {
        onClick?.(e as MouseEvent<HTMLAnchorElement>);
        if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) {
            return;
        }
        e.preventDefault();
        if (method === 'post') {
            void fetch(ziel, { method: 'POST', headers: { 'X-Saga-CSRF': shared.csrf } }).then(() => {
                teileSetzen({ auth: { user: null } });
                router.visit('/login', { replace: true });
            });
            return;
        }
        router.visit(ziel);
    };
    if (as === 'button') {
        return createElement('button', { type: 'button', ...rest, onClick: klick }, children);
    }

    return createElement('a', { href: ziel, ...rest, onClick: klick }, children);
}

export function Head({ title }: { title?: string }) {
    useEffect(() => {
        document.title = title ? `${title} - Saga` : 'Saga';
    }, [title]);

    return null;
}

export function starten(r: Route[]) {
    routen = r;
    window.addEventListener('popstate', () => void laden(window.location.pathname + window.location.search));
    void laden(window.location.pathname + window.location.search + window.location.hash, { ersetzen: true });
}
