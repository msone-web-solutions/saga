import type { FormEvent } from 'react';
import { useState } from 'react';
import AuthRahmen from '@/components/auth-rahmen';
import PasswordInput from '@/components/password-input';
import { Button } from '@/components/ui/button';
import { Label } from '@/components/ui/label';
import { senden } from '@/lib/api';
import { Head, router, teileSetzen } from '@/lib/inertia';

/** Einmal-Link aus `saga nutzer neu`: Der Schlüssel steht im Fragment (#…) und erreicht keinen Server-Log. */
export default function Einrichten() {
    const schluessel = window.location.hash.slice(1);
    const [passwort, setPasswort] = useState('');
    const [wdh, setWdh] = useState('');
    const [fehler, setFehler] = useState(schluessel ? '' : 'Der Link ist unvollständig. Bitte den ganzen Einrichtungslink öffnen.');

    const absenden = async (e: FormEvent) => {
        e.preventDefault();
        if (passwort !== wdh) {
            setFehler('Die beiden Passwörter stimmen nicht überein.');
            return;
        }
        const r = await senden<{ user: never; csrf: string; fehler?: string }>('/auth/einrichten', { schluessel, passwort });
        if (!r.ok) {
            setFehler(r.daten.fehler ?? 'Einrichtung fehlgeschlagen.');
            return;
        }
        history.replaceState({}, '', '/einrichten');
        teileSetzen({ auth: { user: r.daten.user }, csrf: r.daten.csrf });
        router.visit('/konto', { replace: true });
    };

    return (
        <AuthRahmen titel="Zugang einrichten" text="Lege dein Passwort fest. Danach kannst du unter Konto einen Passkey hinzufügen.">
            <Head title="Zugang einrichten" />
            <form onSubmit={absenden} className="flex flex-col gap-4">
                <div className="grid gap-2">
                    <Label htmlFor="passwort">Neues Passwort (mindestens 12 Zeichen)</Label>
                    <PasswordInput id="passwort" autoComplete="new-password" minLength={12} required value={passwort} onChange={(e) => setPasswort(e.target.value)} />
                </div>
                <div className="grid gap-2">
                    <Label htmlFor="wdh">Passwort wiederholen</Label>
                    <PasswordInput id="wdh" autoComplete="new-password" minLength={12} required value={wdh} onChange={(e) => setWdh(e.target.value)} />
                </div>
                {fehler && <p role="alert" className="text-sm text-red-600 dark:text-red-400">{fehler}</p>}
                <Button type="submit" disabled={!schluessel}>
                    Passwort festlegen
                </Button>
            </form>
        </AuthRahmen>
    );
}
