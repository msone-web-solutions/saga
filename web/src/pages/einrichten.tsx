import type { FormEvent } from 'react';
import { useState } from 'react';
import AuthRahmen from '@/components/auth-rahmen';
import PasswordInput from '@/components/password-input';
import { Button } from '@/components/ui/button';
import { Label } from '@/components/ui/label';
import { senden } from '@/lib/api';
import { t } from '@/lib/i18n';
import { Head, router, teileSetzen } from '@/lib/inertia';

/** Einmal-Link aus `saga user new`: Der Schlüssel steht im Fragment (#…) und erreicht keinen Server-Log. */
export default function Einrichten() {
    const schluessel = window.location.hash.slice(1);
    const [passwort, setPasswort] = useState('');
    const [wdh, setWdh] = useState('');
    // null: Link unvollständig (Text folgt der gewählten Sprache)
    const [fehler, setFehler] = useState<string | null>(schluessel ? '' : null);

    const absenden = async (e: FormEvent) => {
        e.preventDefault();
        if (passwort !== wdh) {
            setFehler(t('setup.mismatch'));
            return;
        }
        const r = await senden<{ user: never; csrf: string; error?: string }>('/auth/setup', { key: schluessel, password: passwort });
        if (!r.ok) {
            setFehler(r.daten.error ?? t('setup.failed'));
            return;
        }
        history.replaceState({}, '', '/setup');
        teileSetzen({ auth: { user: r.daten.user }, csrf: r.daten.csrf });
        router.visit('/account', { replace: true });
    };

    return (
        <AuthRahmen titel={t('setup.title')} text={t('setup.text')}>
            <Head title={t('setup.title')} />
            <form onSubmit={absenden} className="flex flex-col gap-4">
                <div className="grid gap-2">
                    <Label htmlFor="passwort">{t('account.new_password')}</Label>
                    <PasswordInput id="passwort" autoComplete="new-password" minLength={12} required value={passwort} onChange={(e) => setPasswort(e.target.value)} />
                </div>
                <div className="grid gap-2">
                    <Label htmlFor="wdh">{t('setup.repeat')}</Label>
                    <PasswordInput id="wdh" autoComplete="new-password" minLength={12} required value={wdh} onChange={(e) => setWdh(e.target.value)} />
                </div>
                {fehler !== '' && <p role="alert" className="text-sm text-red-600 dark:text-red-400">{fehler ?? t('setup.incomplete')}</p>}
                <Button type="submit" disabled={!schluessel}>
                    {t('setup.submit')}
                </Button>
            </form>
        </AuthRahmen>
    );
}
