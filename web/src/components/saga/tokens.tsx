import type { FormEvent } from 'react';
import { useEffect, useState } from 'react';
import { Panel } from '@/components/saga/parts';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { json, senden } from '@/lib/api';
import { when } from '@/lib/saga';

type TokenSicht = { name: string; rollen: string[]; repos?: string[]; erstellt: string; besitzer?: string; nur_branches?: boolean; maschine?: boolean };

/** Auswahl im Formular → was der Server bekommt. */
const arten: Record<string, { text: string; rollen: string[]; nur_branches?: boolean; maschine?: boolean; person?: boolean }> = {
    runner: { text: 'Runner (alle Jobs)', rollen: ['runner'] },
    'runner-branches': { text: 'Runner nur für Branches (keine Secrets)', rollen: ['runner'], nur_branches: true },
    lesen: { text: 'lesen', rollen: ['lesen'] },
    maschine: { text: 'schreiben – Agent oder Skript', rollen: ['schreiben'], maschine: true },
    person: { text: 'schreiben – persönlich', rollen: ['schreiben'], person: true },
};

/** Runner registrieren und Maschinen-Zugänge anlegen (nur Admins). */
export function TokenVerwaltung() {
    const [liste, setListe] = useState<TokenSicht[]>([]);
    const [name, setName] = useState('');
    const [rolle, setRolle] = useState('runner');
    const [besitzer, setBesitzer] = useState('');
    const [neu, setNeu] = useState<{ name: string; token: string } | null>(null);
    const [meldung, setMeldung] = useState('');
    const laden = () => json<TokenSicht[]>('/api/tokens').then(setListe).catch(() => setListe([]));
    useEffect(() => {
        void laden();
    }, []);
    const anlegen = async (e: FormEvent) => {
        e.preventDefault();
        const r = await senden<{ name: string; token: string; fehler?: string }>('/api/tokens', {
            name,
            rollen: arten[rolle].rollen,
            nur_branches: arten[rolle].nur_branches ?? false,
            maschine: arten[rolle].maschine ?? false,
            besitzer: arten[rolle].person ? besitzer : '',
        });
        if (r.ok) {
            setNeu(r.daten);
            setName('');
            setMeldung('');
        } else {
            setMeldung(r.daten.fehler || `Hat nicht geklappt (${r.status}).`);
        }
        void laden();
    };
    const entziehen = async (n: string) => {
        const r = await senden(`/api/tokens?name=${encodeURIComponent(n)}`, undefined, 'DELETE');
        setMeldung(r.ok ? `Token ${n} entzogen.` : 'Entziehen fehlgeschlagen.');
        void laden();
    };
    return (
        <Panel title="Tokens (Runner und Maschinen)">
            <form onSubmit={anlegen} className="flex flex-wrap items-end gap-3 p-4">
                <div className="grid gap-1.5">
                    <Label htmlFor="tok-name">Name</Label>
                    <Input id="tok-name" required value={name} onChange={(e) => setName(e.target.value)} placeholder="runner-bau-1" className="w-56" />
                </div>
                <div className="grid gap-1.5">
                    <Label htmlFor="tok-rolle">Rolle</Label>
                    <select id="tok-rolle" value={rolle} onChange={(e) => setRolle(e.target.value)} className="h-9 rounded-md border bg-transparent px-2 text-sm">
                        {Object.entries(arten).map(([k, a]) => (
                            <option key={k} value={k}>
                                {a.text}
                            </option>
                        ))}
                    </select>
                </div>
                {arten[rolle].person && (
                    <div className="grid gap-1.5">
                        <Label htmlFor="tok-besitzer">Benutzer</Label>
                        <Input id="tok-besitzer" required value={besitzer} onChange={(e) => setBesitzer(e.target.value)} placeholder="anna" className="w-40" />
                    </div>
                )}
                <Button type="submit">Token anlegen</Button>
            </form>
            {neu && (
                <div className="mx-4 mb-4 rounded-lg border border-amber-500/40 bg-amber-500/10 p-3 text-sm">
                    <p className="font-medium">Token für {neu.name} – wird nur jetzt angezeigt:</p>
                    <code className="mt-1 block break-all select-all">{neu.token}</code>
                    {rolle.startsWith('runner') && (
                        <p className="mt-2 text-xs text-muted-foreground">
                            Auf dem Runner-Rechner in eine Datei (0600) legen und starten: <code>saga runner -server {window.location.origin} -token-datei /etc/saga/runner.token</code>
                        </p>
                    )}
                </div>
            )}
            <ul className="divide-y border-t text-sm">
                {liste.map((t) => (
                    <li key={t.name} className="flex flex-wrap items-center gap-3 px-4 py-2">
                        <span className="font-medium">{t.name}</span>
                        <span className="text-xs text-muted-foreground">{t.rollen.join(', ')}</span>
                        {t.besitzer ? <span className="text-xs text-muted-foreground">gehört {t.besitzer}</span> : null}
                        {t.nur_branches ? <span className="text-xs text-muted-foreground">nur Branches</span> : null}
                        {t.maschine ? <span className="text-xs text-muted-foreground">Maschine</span> : null}
                        {t.rollen.includes('schreiben') && !t.besitzer && !t.maschine ? (
                            <span className="text-xs text-amber-600 dark:text-amber-400">nicht zugeordnet – sperrt Freigaben</span>
                        ) : null}
                        {t.repos?.length ? <span className="text-xs text-muted-foreground">nur {t.repos.join(', ')}</span> : null}
                        <span className="ml-auto text-xs text-muted-foreground">{when(t.erstellt)}</span>
                        <Button size="sm" variant="ghost" onClick={() => entziehen(t.name)}>
                            Entziehen
                        </Button>
                    </li>
                ))}
            </ul>
            {meldung && <p className="border-t px-4 py-2 text-xs" role="status">{meldung}</p>}
        </Panel>
    );
}
