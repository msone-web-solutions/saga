import type { FormEvent } from 'react';
import { useEffect, useState } from 'react';
import { Panel } from '@/components/saga/parts';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { json, senden } from '@/lib/api';
import type { Key } from '@/lib/i18n';
import { t, tr } from '@/lib/i18n';
import { when } from '@/lib/saga';

type TokenSicht = { name: string; roles: string[]; repos?: string[]; created: string; owner?: string; branches_only?: boolean; machine?: boolean };

/** Auswahl im Formular → was der Server bekommt. */
const arten: Record<string, { text: Key; roles: string[]; branches_only?: boolean; machine?: boolean; person?: boolean }> = {
    runner: { text: 'tokens.kind_runner', roles: ['runner'] },
    'runner-branches': { text: 'tokens.kind_runner_branches', roles: ['runner'], branches_only: true },
    read: { text: 'tokens.kind_read', roles: ['read'] },
    machine: { text: 'tokens.kind_machine', roles: ['write'], machine: true },
    person: { text: 'tokens.kind_person', roles: ['write'], person: true },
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
        const r = await senden<{ name: string; token: string; error?: string }>('/api/tokens', {
            name,
            roles: arten[rolle].roles,
            branches_only: arten[rolle].branches_only ?? false,
            machine: arten[rolle].machine ?? false,
            owner: arten[rolle].person ? besitzer : '',
        });
        if (r.ok) {
            setNeu(r.daten);
            setName('');
            setMeldung('');
        } else {
            setMeldung(r.daten.error || t('common.failed_status', { status: r.status }));
        }
        void laden();
    };
    const entziehen = async (n: string) => {
        const r = await senden(`/api/tokens?name=${encodeURIComponent(n)}`, undefined, 'DELETE');
        setMeldung(r.ok ? t('tokens.revoked', { name: n }) : t('tokens.revoke_failed'));
        void laden();
    };
    return (
        <Panel title={t('tokens.title')}>
            <form onSubmit={anlegen} className="flex flex-wrap items-end gap-3 p-4">
                <div className="grid gap-1.5">
                    <Label htmlFor="tok-name">{t('common.name')}</Label>
                    <Input id="tok-name" required value={name} onChange={(e) => setName(e.target.value)} placeholder="runner-build-1" className="w-56" />
                </div>
                <div className="grid gap-1.5">
                    <Label htmlFor="tok-rolle">{t('tokens.role')}</Label>
                    <select id="tok-rolle" value={rolle} onChange={(e) => setRolle(e.target.value)} className="h-9 rounded-md border bg-transparent px-2 text-sm">
                        {Object.entries(arten).map(([k, a]) => (
                            <option key={k} value={k}>
                                {t(a.text)}
                            </option>
                        ))}
                    </select>
                </div>
                {arten[rolle].person && (
                    <div className="grid gap-1.5">
                        <Label htmlFor="tok-besitzer">{t('tokens.user')}</Label>
                        <Input id="tok-besitzer" required value={besitzer} onChange={(e) => setBesitzer(e.target.value)} placeholder="anna" className="w-40" />
                    </div>
                )}
                <Button type="submit">{t('tokens.create')}</Button>
            </form>
            {neu && (
                <div className="mx-4 mb-4 rounded-lg border border-amber-500/40 bg-amber-500/10 p-3 text-sm">
                    <p className="font-medium">{t('tokens.shown_once', { name: neu.name })}</p>
                    <code className="mt-1 block break-all select-all">{neu.token}</code>
                    {rolle.startsWith('runner') && (
                        <p className="mt-2 text-xs text-muted-foreground">
                            {tr('tokens.runner_hint', { cmd: <code>saga runner -server {window.location.origin} -token-file /etc/saga/runner.token</code> })}
                        </p>
                    )}
                </div>
            )}
            <ul className="divide-y border-t text-sm">
                {liste.map((tok) => (
                    <li key={tok.name} className="flex flex-wrap items-center gap-3 px-4 py-2">
                        <span className="font-medium">{tok.name}</span>
                        <span className="text-xs text-muted-foreground">{tok.roles.join(', ')}</span>
                        {tok.owner ? <span className="text-xs text-muted-foreground">{t('tokens.owned_by', { owner: tok.owner })}</span> : null}
                        {tok.branches_only ? <span className="text-xs text-muted-foreground">{t('tokens.branches_only')}</span> : null}
                        {tok.machine ? <span className="text-xs text-muted-foreground">{t('tokens.machine')}</span> : null}
                        {tok.roles.includes('write') && !tok.owner && !tok.machine ? (
                            <span className="text-xs text-amber-600 dark:text-amber-400">{t('tokens.unassigned')}</span>
                        ) : null}
                        {tok.repos?.length ? <span className="text-xs text-muted-foreground">{t('tokens.only_repos', { repos: tok.repos.join(', ') })}</span> : null}
                        <span className="ml-auto text-xs text-muted-foreground">{when(tok.created)}</span>
                        <Button size="sm" variant="ghost" onClick={() => entziehen(tok.name)}>
                            {t('tokens.revoke')}
                        </Button>
                    </li>
                ))}
            </ul>
            {meldung && <p className="border-t px-4 py-2 text-xs" role="status">{meldung}</p>}
        </Panel>
    );
}
