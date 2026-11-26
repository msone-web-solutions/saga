import { Head, Link } from '@inertiajs/react';
import { File, Folder, FolderGit } from 'lucide-react';
import { useEffect, useState } from 'react';
import { Empty, Panel, SagaDown } from '@/components/saga/parts';
import { json } from '@/lib/api';
import { commitUrl, short, when } from '@/lib/saga';
import type { BaumEintrag, BlameZeile, Commit, Repo, SagaPage } from '@/types/saga';

type Datei = { pfad: string; groesse: number; inhalt?: string; binaer?: boolean; zu_gross?: boolean };

const codeUrl = (repo: string, ref: string, pfad: string) =>
    `/repos/${encodeURIComponent(repo)}/code?ref=${encodeURIComponent(ref)}${pfad ? `&pfad=${encodeURIComponent(pfad)}` : ''}`;

export default function Code({ down, repo, pfad, baum, datei, historie, ...rest }: SagaPage<{ repo: Repo; pfad: string; baum: BaumEintrag[] | null; datei: Datei | null; historie: Commit[] }>) {
    const ref = (rest as { refName?: string }).refName ?? 'main';
    const [blame, setBlame] = useState<BlameZeile[] | null>(null);
    const [blameAn, setBlameAn] = useState(false);
    useEffect(() => {
        setBlame(null);
        setBlameAn(false);
    }, [pfad, ref]);
    useEffect(() => {
        if (blameAn && !blame && repo && pfad) {
            json<BlameZeile[]>(`/api/repos/${encodeURIComponent(repo.name)}/blame?ref=${encodeURIComponent(ref)}&pfad=${encodeURIComponent(pfad)}`).then(setBlame).catch(() => setBlame([]));
        }
    }, [blameAn, blame, repo, pfad, ref]);
    if (down || !repo) {
        return (
            <>
                <Head title="Code" />
                <SagaDown />
            </>
        );
    }
    const teile = (pfad ?? '').split('/').filter(Boolean);
    return (
        <>
            <Head title={`${pfad || repo.name} · Code`} />
            <div className="flex flex-col gap-4 p-4">
                <div className="flex flex-wrap items-center gap-2 text-sm">
                    <Link href={`/repos/${encodeURIComponent(repo.name)}`} className="font-semibold hover:underline">
                        {repo.name}
                    </Link>
                    <select aria-label="Branch" value={ref} onChange={(e) => (window.location.href = codeUrl(repo.name, e.target.value, pfad ?? ''))} className="h-8 rounded-md border bg-transparent px-2 text-xs">
                        {repo.branches.map((b) => (
                            <option key={b.name}>{b.name}</option>
                        ))}
                    </select>
                    <nav aria-label="Pfad" className="flex flex-wrap items-center gap-1 font-mono text-xs">
                        <Link href={codeUrl(repo.name, ref, '')} className="hover:underline">
                            /
                        </Link>
                        {teile.map((t, i) => (
                            <span key={i} className="flex items-center gap-1">
                                <Link href={codeUrl(repo.name, ref, teile.slice(0, i + 1).join('/'))} className="hover:underline">
                                    {t}
                                </Link>
                                {i < teile.length - 1 && '/'}
                            </span>
                        ))}
                    </nav>
                </div>

                {baum && (
                    <Panel title="Dateien">
                        {baum.length === 0 ? (
                            <Empty>Leerer Ordner.</Empty>
                        ) : (
                            <ul className="divide-y text-sm">
                                {baum.map((e) => (
                                    <li key={e.pfad} className="flex items-center gap-2 px-4 py-1.5">
                                        {e.typ === 'ordner' ? <Folder className="size-4 text-sky-600 dark:text-sky-400" /> : e.typ === 'modul' ? <FolderGit className="size-4" /> : <File className="size-4 text-muted-foreground" />}
                                        {e.typ === 'modul' ? (
                                            <span>{e.name}</span>
                                        ) : (
                                            <Link href={codeUrl(repo.name, ref, e.pfad)} className="hover:underline">
                                                {e.name}
                                            </Link>
                                        )}
                                        {e.typ === 'datei' && <span className="ml-auto text-xs text-muted-foreground tabular-nums">{e.groesse < 1024 ? `${e.groesse} B` : `${Math.round(e.groesse / 1024)} KB`}</span>}
                                    </li>
                                ))}
                            </ul>
                        )}
                    </Panel>
                )}

                {datei && (
                    <Panel
                        title={datei.pfad}
                        aside={
                            <div className="flex items-center gap-3 text-xs">
                                {datei.inhalt !== undefined && (
                                    <label className="flex items-center gap-1">
                                        <input type="checkbox" checked={blameAn} onChange={(e) => setBlameAn(e.target.checked)} /> Blame
                                    </label>
                                )}
                                <a href={`/api/repos/${encodeURIComponent(repo.name)}/datei?ref=${encodeURIComponent(ref)}&pfad=${encodeURIComponent(datei.pfad)}&roh=1`} className="underline">
                                    Herunterladen
                                </a>
                            </div>
                        }
                    >
                        {datei.inhalt === undefined ? (
                            <Empty>{datei.zu_gross ? 'Datei ist zu groß für die Anzeige.' : 'Binärdatei – nur zum Herunterladen.'}</Empty>
                        ) : (
                            <div className="overflow-x-auto">
                                <table className="w-full font-mono text-xs">
                                    <tbody>
                                        {(blameAn && blame ? blame.map((b) => b.text) : datei.inhalt.replace(/\n$/, '').split('\n')).map((z, i) => {
                                            const b = blameAn && blame ? blame[i] : null;
                                            const neu = b && (i === 0 || blame![i - 1].sha !== b.sha);
                                            return (
                                                <tr key={i} className={neu ? 'border-t' : ''}>
                                                    {blameAn && (
                                                        <td className="w-64 max-w-64 truncate px-2 align-top text-muted-foreground">
                                                            {neu && b ? (
                                                                <Link href={commitUrl(repo.name, b.sha)} className="hover:underline" title={b.titel}>
                                                                    {short(b.sha)} {b.autor}
                                                                </Link>
                                                            ) : null}
                                                        </td>
                                                    )}
                                                    <td className="w-12 px-2 text-right text-muted-foreground select-none">{i + 1}</td>
                                                    <td className="px-2 whitespace-pre">{z}</td>
                                                </tr>
                                            );
                                        })}
                                    </tbody>
                                </table>
                            </div>
                        )}
                    </Panel>
                )}

                <Panel title={pfad ? `Historie von ${pfad}` : 'Historie'}>
                    {!historie || historie.length === 0 ? (
                        <Empty>Keine Commits.</Empty>
                    ) : (
                        <ul className="divide-y text-sm">
                            {historie.slice(0, 30).map((c) => (
                                <li key={c.sha} className="flex gap-3 px-4 py-1.5">
                                    <Link href={commitUrl(repo.name, c.sha)} className="font-mono text-xs hover:underline">
                                        {short(c.sha)}
                                    </Link>
                                    <span className="min-w-0 flex-1 truncate">{c.subject}</span>
                                    <span className="text-xs whitespace-nowrap text-muted-foreground">
                                        {c.author} · {when(c.time)}
                                    </span>
                                </li>
                            ))}
                        </ul>
                    )}
                </Panel>
            </div>
        </>
    );
}
