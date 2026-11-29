import { KeyRound } from 'lucide-react';
import type { FormEvent } from 'react';
import { useState } from 'react';
import AuthRahmen from '@/components/auth-rahmen';
import PasswordInput from '@/components/password-input';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { senden } from '@/lib/api';
import { t } from '@/lib/i18n';
import { Head, router, teileSetzen } from '@/lib/inertia';
import { passkeyPruefen, passkeysMoeglich } from '@/lib/passkey';

type Ich = { user: never; csrf: string };

function weiter(d: Ich) {
    teileSetzen({ auth: { user: d.user }, csrf: d.csrf });
    const such = new URLSearchParams(window.location.search);
    const ziel = such.get('next') ?? such.get('ziel') ?? '/';
    router.visit(ziel.startsWith('/') && !ziel.startsWith('//') ? ziel : '/', { replace: true });
}

export default function Anmelden() {
    const [name, setName] = useState('');
    const [passwort, setPasswort] = useState('');
    const [fehler, setFehler] = useState('');
    const [laeuft, setLaeuft] = useState(false);

    const mitPasswort = async (e: FormEvent) => {
        e.preventDefault();
        setLaeuft(true);
        setFehler('');
        const r = await senden<Ich & { error?: string }>('/auth/login', { name, password: passwort });
        setLaeuft(false);
        if (r.ok) {
            weiter(r.daten);
        } else {
            setFehler(r.daten.error ?? t('login.failed'));
        }
    };

    const mitPasskey = async () => {
        setFehler('');
        try {
            const start = await senden<{ options: never; error?: string }>('/auth/passkey/login/start');
            if (!start.ok) throw new Error(start.daten.error);
            const antwort = await passkeyPruefen(start.daten.options);
            const r = await senden<Ich & { error?: string }>('/auth/passkey/login/finish', antwort);
            if (!r.ok) throw new Error(r.daten.error);
            weiter(r.daten);
        } catch (e) {
            const n = (e as Error).name;
            setFehler(n === 'NotAllowedError' ? t('login.passkey_canceled') : (e as Error).message || t('login.passkey_failed'));
        }
    };

    return (
        <AuthRahmen titel={t('login.title')}>
            <Head title={t('login.head')} />
            {passkeysMoeglich() && (
                <>
                    <Button type="button" size="lg" onClick={mitPasskey}>
                        <KeyRound /> {t('login.passkey')}
                    </Button>
                    <div className="flex items-center gap-3 text-xs text-muted-foreground">
                        <span className="h-px flex-1 bg-border" />
                        {t('login.or_password')}
                        <span className="h-px flex-1 bg-border" />
                    </div>
                </>
            )}
            <form onSubmit={mitPasswort} className="flex flex-col gap-4">
                <div className="grid gap-2">
                    <Label htmlFor="name">{t('login.username')}</Label>
                    <Input id="name" autoComplete="username webauthn" required value={name} onChange={(e) => setName(e.target.value)} />
                </div>
                <div className="grid gap-2">
                    <Label htmlFor="passwort">{t('login.password')}</Label>
                    <PasswordInput id="passwort" autoComplete="current-password" required value={passwort} onChange={(e) => setPasswort(e.target.value)} />
                </div>
                {fehler && <p role="alert" className="text-sm text-red-600 dark:text-red-400">{fehler}</p>}
                <Button type="submit" variant="outline" disabled={laeuft}>
                    {t('login.submit')}
                </Button>
            </form>
        </AuthRahmen>
    );
}
