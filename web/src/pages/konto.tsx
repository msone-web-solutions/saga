import { KeyRound, Trash2 } from 'lucide-react';
import type { FormEvent } from 'react';
import { useState } from 'react';
import AppearanceTabs from '@/components/appearance-tabs';
import type { SSHSchluessel } from '@/components/ssh-schluessel';
import { SSHSchluesselVerwaltung } from '@/components/ssh-schluessel';
import Heading from '@/components/heading';
import PasswordInput from '@/components/password-input';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { senden } from '@/lib/api';
import { Head, router, usePage } from '@/lib/inertia';
import { passkeyErstellen, passkeysMoeglich } from '@/lib/passkey';
import { when } from '@/lib/saga';

type Passkey = { id: string; name: string; erstellt: string; zuletzt?: string };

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
            const start = await senden<{ optionen: never; fehler?: string }>('/auth/passkey/neu/start');
            if (!start.ok) throw new Error(start.daten.fehler);
            const antwort = await passkeyErstellen(start.daten.optionen);
            const r = await senden<{ fehler?: string }>('/auth/passkey/neu/ende', { name: name || 'Passkey', antwort });
            if (!r.ok) throw new Error(r.daten.fehler);
            setName('');
            setMeldung('Passkey hinzugefügt.');
            router.reload();
        } catch (e) {
            setMeldung((e as Error).name === 'NotAllowedError' ? 'Abgebrochen.' : (e as Error).message || 'Passkey konnte nicht angelegt werden.');
        }
    };

    const entfernen = async (p: Passkey) => {
        const r = await senden(`/auth/passkeys/${encodeURIComponent(p.id)}`, undefined, 'DELETE');
        setMeldung(r.ok ? `Passkey „${p.name}“ entfernt.` : 'Entfernen fehlgeschlagen.');
        router.reload();
    };

    const passwortAendern = async (e: FormEvent) => {
        e.preventDefault();
        const r = await senden<{ fehler?: string }>('/auth/passwort', { alt, neu });
        setPwMeldung(r.ok ? 'Passwort geändert. Andere Sitzungen sind abgemeldet.' : (r.daten.fehler ?? 'Ändern fehlgeschlagen.'));
        if (r.ok) {
            setAlt('');
            setNeu('');
        }
    };

    return (
        <div className="flex max-w-4xl flex-col gap-8 p-4 md:p-6">
            <Head title="Konto" />
            <Heading title="Konto" description={`Angemeldet als ${auth.user?.name ?? ''}`} />

            <Abschnitt titel="Passkeys" text="Anmelden ohne Passwort, mit Touch ID, Face ID oder Sicherheitsschlüssel.">
                {passkeys.length === 0 ? (
                    <p className="text-sm text-muted-foreground">Noch kein Passkey angelegt.</p>
                ) : (
                    <ul className="divide-y rounded-lg border">
                        {passkeys.map((p) => (
                            <li key={p.id} className="flex items-center gap-3 px-4 py-3">
                                <KeyRound className="size-4 text-muted-foreground" />
                                <div className="min-w-0 flex-1">
                                    <div className="truncate text-sm font-medium">{p.name}</div>
                                    <div className="text-xs text-muted-foreground">
                                        angelegt {when(p.erstellt)}
                                        {p.zuletzt ? ` · zuletzt benutzt ${when(p.zuletzt)}` : ''}
                                    </div>
                                </div>
                                <Button variant="ghost" size="icon" aria-label={`Passkey ${p.name} entfernen`} onClick={() => entfernen(p)}>
                                    <Trash2 />
                                </Button>
                            </li>
                        ))}
                    </ul>
                )}
                {passkeysMoeglich() ? (
                    <form onSubmit={hinzufuegen} className="flex flex-wrap items-end gap-3">
                        <div className="grid min-w-48 flex-1 gap-2">
                            <Label htmlFor="pk-name">Name des Geräts</Label>
                            <Input id="pk-name" placeholder="z. B. MacBook" value={name} onChange={(e) => setName(e.target.value)} />
                        </div>
                        <Button type="submit">Passkey hinzufügen</Button>
                    </form>
                ) : (
                    <p className="text-sm text-muted-foreground">Dieser Browser unterstützt keine Passkeys.</p>
                )}
                {meldung && <p className="text-sm" role="status">{meldung}</p>}
            </Abschnitt>

            <Abschnitt titel="SSH-Schlüssel" text="Für git clone und push über ssh:// – ohne Token.">
                <SSHSchluesselVerwaltung liste={ssh ?? []} />
            </Abschnitt>

            <Abschnitt titel="Passwort" text="Nach dem Ändern sind alle anderen Sitzungen abgemeldet.">
                <form onSubmit={passwortAendern} className="flex max-w-md flex-col gap-4">
                    <div className="grid gap-2">
                        <Label htmlFor="alt">Aktuelles Passwort</Label>
                        <PasswordInput id="alt" autoComplete="current-password" required value={alt} onChange={(e) => setAlt(e.target.value)} />
                    </div>
                    <div className="grid gap-2">
                        <Label htmlFor="neu">Neues Passwort (mindestens 12 Zeichen)</Label>
                        <PasswordInput id="neu" autoComplete="new-password" minLength={12} required value={neu} onChange={(e) => setNeu(e.target.value)} />
                    </div>
                    <Button type="submit" variant="outline" className="self-start">
                        Passwort ändern
                    </Button>
                    {pwMeldung && <p className="text-sm" role="status">{pwMeldung}</p>}
                </form>
            </Abschnitt>

            <Abschnitt titel="Darstellung" text="Hell, dunkel oder wie das System.">
                <AppearanceTabs />
            </Abschnitt>
        </div>
    );
}
