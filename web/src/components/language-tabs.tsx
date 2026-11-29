import { Languages } from 'lucide-react';
import type { HTMLAttributes } from 'react';
import { LANGS, setLang, t, useLang } from '@/lib/i18n';
import { cn } from '@/lib/utils';

/** Sprachwahl im Stil der Darstellungs-Umschalter; gespeichert je Browser. */
export default function LanguageTabs({ className = '', ...props }: HTMLAttributes<HTMLDivElement>) {
    const lang = useLang();

    return (
        <div role="group" aria-label={t('account.language')} className={cn('inline-flex gap-1 rounded-lg bg-neutral-100 p-1 dark:bg-neutral-800', className)} {...props}>
            {LANGS.map(({ value, label }) => (
                <button
                    key={value}
                    type="button"
                    lang={value}
                    aria-pressed={lang === value}
                    onClick={() => setLang(value)}
                    className={cn(
                        'flex items-center rounded-md px-3.5 py-1.5 transition-colors',
                        lang === value
                            ? 'bg-white shadow-xs dark:bg-neutral-700 dark:text-neutral-100'
                            : 'text-neutral-500 hover:bg-neutral-200/60 hover:text-black dark:text-neutral-400 dark:hover:bg-neutral-700/60',
                    )}
                >
                    <Languages className="-ml-1 h-4 w-4" />
                    <span className="ml-1.5 text-sm">{label}</span>
                </button>
            ))}
        </div>
    );
}

/** Schlichte Sprachwahl für die Seiten ohne Anmeldung. */
export function LanguageLinks() {
    const lang = useLang();

    return (
        <div role="group" aria-label={t('auth.language')} className="flex justify-center gap-3 text-xs text-muted-foreground">
            {LANGS.map(({ value, label }) => (
                <button
                    key={value}
                    type="button"
                    lang={value}
                    aria-pressed={lang === value}
                    onClick={() => setLang(value)}
                    className={cn('underline-offset-4 hover:underline', lang === value && 'font-medium text-foreground')}
                >
                    {label}
                </button>
            ))}
        </div>
    );
}
