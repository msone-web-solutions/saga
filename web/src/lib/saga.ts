export const statusLabel: Record<string, string> = {
    created: 'wartet auf Vorgänger',
    manual: 'wartet auf Start',
    queued: 'wartet',
    running: 'läuft',
    success: 'grün',
    failed: 'rot',
    canceled: 'abgebrochen',
    superseded: 'überholt',
    skipped: 'übersprungen',
    gelandet: 'gelandet',
    none: 'kein Lauf',
};

export const statusClass: Record<string, string> = {
    created: 'text-muted-foreground',
    manual: 'text-violet-600 dark:text-violet-400',
    queued: 'text-amber-600 dark:text-amber-400',
    running: 'text-sky-600 dark:text-sky-400',
    success: 'text-emerald-600 dark:text-emerald-400',
    failed: 'text-red-600 dark:text-red-400',
    canceled: 'text-muted-foreground',
    superseded: 'text-muted-foreground',
    skipped: 'text-muted-foreground',
    gelandet: 'text-emerald-600 dark:text-emerald-400',
    none: 'text-muted-foreground',
};

export function ms(n: number): string {
    if (n >= 60000) {
        return `${Math.floor(n / 60000)} min ${Math.round((n % 60000) / 1000)} s`;
    }

    return n >= 1000 ? `${(n / 1000).toFixed(1)} s` : `${n} ms`;
}

export function clock(t: string): string {
    return new Date(t).toLocaleTimeString('de-DE');
}

export function when(t: string): string {
    return new Date(t).toLocaleString('de-DE', {
        day: '2-digit',
        month: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
    });
}

export const short = (sha: string): string => sha.slice(0, 8);

export const repoUrl = (repo: string, ref?: string): string =>
    `/repos/${encodeURIComponent(repo)}${ref ? `?ref=${encodeURIComponent(ref)}` : ''}`;

export const commitUrl = (repo: string, sha: string): string =>
    `/repos/${encodeURIComponent(repo)}/commits/${sha}`;

export const jobUrl = (id: string): string => `/jobs/${id}`;
