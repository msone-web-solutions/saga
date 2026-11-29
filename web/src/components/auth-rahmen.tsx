import type { ReactNode } from 'react';
import AppLogoIcon from '@/components/app-logo-icon';
import { LanguageLinks } from '@/components/language-tabs';

/** Rahmen der Seiten ohne Anmeldung: Zeichen, Titel, schmale Karte. */
export default function AuthRahmen({ titel, text, children }: { titel: string; text?: string; children: ReactNode }) {
    return (
        <main className="flex min-h-svh items-center justify-center bg-background p-6">
            <div className="flex w-full max-w-sm flex-col gap-6">
                <div className="flex flex-col items-center gap-3 text-center">
                    <AppLogoIcon className="size-12" />
                    <h1 className="text-xl font-semibold tracking-tight">{titel}</h1>
                    {text && <p className="text-sm text-muted-foreground">{text}</p>}
                </div>
                {children}
                <LanguageLinks />
            </div>
        </main>
    );
}
