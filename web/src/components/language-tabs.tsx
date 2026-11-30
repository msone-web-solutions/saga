import { Languages } from 'lucide-react';
import type { HTMLAttributes } from 'react';
import { LANGS, setLang, t, useLang } from '@/lib/i18n';
import { cn } from '@/lib/utils';

/** Sprachwahl im Stil der Darstellungs-Umschalter; gespeichert je Browser. */
export default function LanguageTabs({ className = '', ...props }: HTMLAttributes<HTMLDivElement>) {
    const lang = useLang();

    return (
        <div role="group" aria-label={t('account.language')} className={cn('inline-flex gap-1 rounded-lg bg-paper-3 p-1', className)} {...props}>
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
                            ? 'bg-paper-2 text-ink shadow-xs'
                            : 'text-ink-3 hover:bg-paper-2 hover:text-ink',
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
