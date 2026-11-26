import { KeyRound, Trash2 } from 'lucide-react';
import type { FormEvent } from 'react';
import { useState } from 'react';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { senden } from '@/lib/api';
import { router } from '@/lib/inertia';
import { when } from '@/lib/saga';

export type SSHSchluessel = { name: string; fingerprint: string; erstellt: string };

/** SSH-Schlüssel für git clone/push über ssh://. */
export function SSHSchluesselVerwaltung({ liste }: { liste: SSHSchluessel[] }) {
    const [name, setName] = useState('');
    const [schluessel, setSchluessel] = useState('');
    const [meldung, setMeldung] = useState('');
    const hinzufuegen = async (e: FormEvent) => {
        e.preventDefault();
        const r = await senden<{ fehler?: string }>('/auth/ssh', { name, schluessel });
        setMeldung(r.ok ? 'SSH-Schlüssel hinzugefügt.' : (r.daten.fehler ?? `Hat nicht geklappt (${r.status}).`));
        if (r.ok) {
            setName('');
            setSchluessel('');
        }
        router.reload();
    };
    const entfernen = async (k: SSHSchluessel) => {
        const r = await senden(`/auth/ssh?fp=${encodeURIComponent(k.fingerprint)}`, undefined, 'DELETE');
        setMeldung(r.ok ? `Schlüssel „${k.name}“ entfernt.` : 'Entfernen fehlgeschlagen.');
        router.reload();
    };
    return (
        <>
            {liste.length === 0 ? (
                <p className="text-sm text-muted-foreground">Noch kein SSH-Schlüssel hinterlegt.</p>
            ) : (
                <ul className="divide-y rounded-lg border">
                    {liste.map((k) => (
                        <li key={k.fingerprint} className="flex items-center gap-3 px-4 py-3">
                            <KeyRound className="size-4 text-muted-foreground" />
                            <div className="min-w-0 flex-1">
                                <div className="truncate text-sm font-medium">{k.name || 'ohne Namen'}</div>
                                <div className="truncate font-mono text-xs text-muted-foreground">
                                    {k.fingerprint} · {when(k.erstellt)}
                                </div>
                            </div>
                            <Button variant="ghost" size="icon" aria-label={`SSH-Schlüssel ${k.name} entfernen`} onClick={() => entfernen(k)}>
                                <Trash2 />
                            </Button>
                        </li>
                    ))}
                </ul>
            )}
            <form onSubmit={hinzufuegen} className="flex flex-col gap-3">
                <div className="grid gap-2">
                    <Label htmlFor="ssh-schluessel">Öffentlicher Schlüssel (Inhalt von ~/.ssh/id_ed25519.pub)</Label>
                    <textarea id="ssh-schluessel" required rows={3} value={schluessel} onChange={(e) => setSchluessel(e.target.value)} className="rounded-md border bg-transparent p-2 font-mono text-xs" placeholder="ssh-ed25519 AAAA… name@rechner" />
                </div>
                <div className="flex flex-wrap items-end gap-3">
                    <div className="grid min-w-48 flex-1 gap-2">
                        <Label htmlFor="ssh-name">Name</Label>
                        <Input id="ssh-name" placeholder="z. B. MacBook" value={name} onChange={(e) => setName(e.target.value)} />
                    </div>
                    <Button type="submit" variant="outline">
                        SSH-Schlüssel hinzufügen
                    </Button>
                </div>
            </form>
            {meldung && <p className="text-sm" role="status">{meldung}</p>}
        </>
    );
}
