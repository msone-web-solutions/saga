import { KeyRound, Trash2 } from 'lucide-react';
import type { FormEvent } from 'react';
import { useState } from 'react';
import AppearanceTabs from '@/components/appearance-tabs';
import LanguageTabs from '@/components/language-tabs';
import type { SSHSchluessel } from '@/components/ssh-schluessel';
import { SSHSchluesselVerwaltung } from '@/components/ssh-schluessel';
import Heading from '@/components/heading';
import PasswordInput from '@/components/password-input';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { senden } from '@/lib/api';
import { t } from '@/lib/i18n';
import { Head, router, usePage } from '@/lib/inertia';
import { passkeyErstellen, passkeysMoeglich } from '@/lib/passkey';
import { when } from '@/lib/saga';

type Passkey = { id: string; name: string; created: string; last_used?: string };

function Abschnitt({ titel, text, children }: { titel: string; text: string; children: React.ReactNode }) {
    return (
        <section className="grid gap-4 border-b pb-8 last:border-0 md:grid-cols-[16rem_1fr]">
            <Heading variant="small" title={titel} description={text} />
            <div className="flex min-w-0 flex-col gap-4">{children}</div>
        </section>
    );
}

export default function Konto({ passkeys, ssh }: { passkeys: Passkey[]; ssh: SSHSchluessel[] }) {
    const { auth } = usePage().props;
    const [name, setName] = useState('');
    const [meldung, setMeldung] = useState('');
    const [alt, setAlt] = useState('');
    const [neu, setNeu] = useState('');
    const [pwMeldung, setPwMeldung] = useState('');

    const hinzufuegen = async (e: FormEvent) => {
        e.preventDefault();
        setMeldung('');
        try {
            const start = await senden<{ options: never; error?: string }>('/auth/passkey/register/start');
            if (!start.ok) throw new Error(start.daten.error);
            const antwort = await passkeyErstellen(start.daten.options);
            const r = await senden<{ error?: string }>('/auth/passkey/register/finish', { name: name || 'Passkey', response: antwort });
            if (!r.ok) throw new Error(r.daten.error);
            setName('');
            setMeldung(t('account.passkey_added'));
            router.reload();
        } catch (e) {
            setMeldung((e as Error).name === 'NotAllowedError' ? t('account.canceled') : (e as Error).message || t('account.passkey_add_failed'));
        }
    };

    const entfernen = async (p: Passkey) => {
        const r = await senden(`/auth/passkeys/${encodeURIComponent(p.id)}`, undefined, 'DELETE');
        setMeldung(r.ok ? t('account.passkey_removed', { name: p.name }) : t('common.remove_failed'));
        router.reload();
    };

    const passwortAendern = async (e: FormEvent) => {
        e.preventDefault();
        const r = await senden<{ error?: string }>('/auth/password', { old: alt, new: neu });
        setPwMeldung(r.ok ? t('account.password_changed') : (r.daten.error ?? t('account.password_change_failed')));
        if (r.ok) {
            setAlt('');
            setNeu('');
        }
    };

    return (
        <div className="flex max-w-4xl flex-col gap-8 p-4 md:p-6">
            <Head title={t('account.title')} />
            <Heading title={t('account.title')} description={t('account.signed_in_as', { name: auth.user?.name ?? '' })} />

            <Abschnitt titel={t('account.passkeys')} text={t('account.passkeys_text')}>
                {passkeys.length === 0 ? (
                    <p className="text-sm text-muted-foreground">{t('account.no_passkey')}</p>
                ) : (
                    <ul className="divide-y rounded-lg border">
                        {passkeys.map((p) => (
                            <li key={p.id} className="flex items-center gap-3 px-4 py-3">
                                <KeyRound className="size-4 text-muted-foreground" />
                                <div className="min-w-0 flex-1">
                                    <div className="truncate text-sm font-medium">{p.name}</div>
                                    <div className="text-xs text-muted-foreground">
                                        {t('account.passkey_created', { when: when(p.created) })}
                                        {p.last_used ? t('account.passkey_last_used', { when: when(p.last_used) }) : ''}
                                    </div>
                                </div>
                                <Button variant="ghost" size="icon" aria-label={t('account.passkey_remove', { name: p.name })} onClick={() => entfernen(p)}>
                                    <Trash2 />
                                </Button>
                            </li>
                        ))}
                    </ul>
                )}
                {passkeysMoeglich() ? (
                    <form onSubmit={hinzufuegen} className="flex flex-wrap items-end gap-3">
                        <div className="grid min-w-48 flex-1 gap-2">
                            <Label htmlFor="pk-name">{t('account.device_name')}</Label>
                            <Input id="pk-name" placeholder={t('common.example_device')} value={name} onChange={(e) => setName(e.target.value)} />
                        </div>
                        <Button type="submit">{t('account.passkey_add')}</Button>
                    </form>
                ) : (
                    <p className="text-sm text-muted-foreground">{t('account.passkey_unsupported')}</p>
                )}
                {meldung && <p className="text-sm" role="status">{meldung}</p>}
            </Abschnitt>

            <Abschnitt titel={t('account.ssh')} text={t('account.ssh_text')}>
                <SSHSchluesselVerwaltung liste={ssh ?? []} />
            </Abschnitt>

            <Abschnitt titel={t('account.password')} text={t('account.password_text')}>
                <form onSubmit={passwortAendern} className="flex max-w-md flex-col gap-4">
                    <div className="grid gap-2">
                        <Label htmlFor="alt">{t('account.current_password')}</Label>
                        <PasswordInput id="alt" autoComplete="current-password" required value={alt} onChange={(e) => setAlt(e.target.value)} />
                    </div>
                    <div className="grid gap-2">
                        <Label htmlFor="neu">{t('account.new_password')}</Label>
                        <PasswordInput id="neu" autoComplete="new-password" minLength={12} required value={neu} onChange={(e) => setNeu(e.target.value)} />
                    </div>
                    <Button type="submit" variant="outline" className="self-start">
                        {t('account.password_change')}
                    </Button>
                    {pwMeldung && <p className="text-sm" role="status">{pwMeldung}</p>}
                </form>
            </Abschnitt>

            <Abschnitt titel={t('account.appearance')} text={t('account.appearance_text')}>
                <AppearanceTabs />
            </Abschnitt>

            <Abschnitt titel={t('account.language')} text={t('account.language_text')}>
                <LanguageTabs />
            </Abschnitt>
        </div>
    );
}
