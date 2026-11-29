import { useMemo } from 'react';
import { t } from '@/lib/i18n';
import { cn } from '@/lib/utils';

type FileDiff = { name: string; lines: string[]; added: number; removed: number };

function parse(diff: string): { head: string[]; files: FileDiff[] } {
    const head: string[] = [];
    const files: FileDiff[] = [];
    let current: FileDiff | null = null;

    for (const line of diff.split('\n')) {
        if (line.startsWith('diff --git ')) {
            const m = line.match(/ b\/(.+)$/);
            current = { name: m ? m[1] : line, lines: [], added: 0, removed: 0 };
            files.push(current);
            continue;
        }

        if (!current) {
            head.push(line);
            continue;
        }

        if (line.startsWith('+') && !line.startsWith('+++')) {
            current.added++;
        } else if (line.startsWith('-') && !line.startsWith('---')) {
            current.removed++;
        }

        current.lines.push(line);
    }

    return { head, files };
}

function lineClass(line: string): string {
    if (line.startsWith('@@')) {
        return 'text-sky-600 dark:text-sky-400';
    }

    if (line.startsWith('+++') || line.startsWith('---') || line.startsWith('index ') || line.startsWith('new file') || line.startsWith('deleted file')) {
        return 'text-muted-foreground';
    }

    if (line.startsWith('+')) {
        return 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-400';
    }

    if (line.startsWith('-')) {
        return 'bg-red-500/10 text-red-700 dark:text-red-400';
    }

    return '';
}

export function DiffView({ diff }: { diff: string }) {
    const { files } = useMemo(() => parse(diff), [diff]);

    if (files.length === 0) {
        return <div className="px-4 py-6 text-sm text-muted-foreground">{t('diff.no_files')}</div>;
    }

    return (
        <div className="grid gap-4">
            {files.map((f) => (
                <details key={f.name} open={f.lines.length <= 400} className="min-w-0 overflow-hidden rounded-xl border bg-card">
                    <summary className="flex cursor-pointer items-center gap-3 border-b px-4 py-2 text-sm">
                        <span className="min-w-0 flex-1 truncate font-mono">{f.name}</span>
                        <span className="font-mono text-xs text-emerald-600 dark:text-emerald-400">+{f.added}</span>
                        <span className="font-mono text-xs text-red-600 dark:text-red-400">−{f.removed}</span>
                    </summary>
                    <pre className="overflow-x-auto py-2 font-mono text-xs leading-5">
                        {f.lines.map((line, i) => (
                            <span key={i} className={cn('block min-w-full px-4 whitespace-pre', lineClass(line))}>
                                {line || ' '}
                            </span>
                        ))}
                    </pre>
                </details>
            ))}
        </div>
    );
}

export function diffHead(diff: string): { author: string; date: string; message: string } {
    const { head } = parse(diff);
    // Kopfzeilen des Servers: "Author:"/"Date:" (ältere Fassung "Autor:"/"Datum:").
    const find = (...prefixe: string[]) => {
        for (const p of prefixe) {
            const z = head.find((l) => l.startsWith(p));
            if (z !== undefined) return z.slice(p.length).trim();
        }
        return '';
    };
    const start = head.findIndex((l) => l.startsWith('Date:') || l.startsWith('Datum:'));
    const end = head.findIndex((l, i) => i > start && l === '---');
    const body = head
        .slice(start + 1, end === -1 ? undefined : end)
        .map((l) => l.replace(/^ {4}/, ''))
        .join('\n')
        .trim();

    return { author: find('Author:', 'Autor:'), date: find('Date:', 'Datum:'), message: body };
}
