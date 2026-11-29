import { Head, Link } from '@inertiajs/react';
import { File, Folder, FolderGit } from 'lucide-react';
import { useEffect, useState } from 'react';
import { Empty, Panel, SagaDown } from '@/components/saga/parts';
import { json } from '@/lib/api';
import { t } from '@/lib/i18n';
import { commitUrl, short, when } from '@/lib/saga';
import type { BaumEintrag, BlameZeile, Commit, Repo, SagaPage } from '@/types/saga';

type Datei = { path: string; size: number; content?: string; binary?: boolean; too_large?: boolean };

const codeUrl = (repo: string, ref: string, pfad: string) =>
    `/repos/${encodeURIComponent(repo)}/code?ref=${encodeURIComponent(ref)}${pfad ? `&path=${encodeURIComponent(pfad)}` : ''}`;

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
            json<BlameZeile[]>(`/api/repos/${encodeURIComponent(repo.name)}/blame?ref=${encodeURIComponent(ref)}&path=${encodeURIComponent(pfad)}`).then(setBlame).catch(() => setBlame([]));
        }
    }, [blameAn, blame, repo, pfad, ref]);
    if (down || !repo) {
        return (
            <>
                <Head title={t('code.head')} />
                <SagaDown />
            </>
        );
    }
    const teile = (pfad ?? '').split('/').filter(Boolean);
    return (
        <>
            <Head title={`${pfad || repo.name} · ${t('code.head')}`} />
            <div className="flex flex-col gap-4 p-4">
                <div className="flex flex-wrap items-center gap-2 text-sm">
                    <Link href={`/repos/${encodeURIComponent(repo.name)}`} className="font-semibold hover:underline">
                        {repo.name}
                    </Link>
                    <select aria-label={t('repo.branch')} value={ref} onChange={(e) => (window.location.href = codeUrl(repo.name, e.target.value, pfad ?? ''))} className="h-8 rounded-md border bg-transparent px-2 text-xs">
                        {repo.branches.map((b) => (
                            <option key={b.name}>{b.name}</option>
                        ))}
                    </select>
                    <nav aria-label={t('code.path')} className="flex flex-wrap items-center gap-1 font-mono text-xs">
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
                    <Panel title={t('code.files')}>
                        {baum.length === 0 ? (
                            <Empty>{t('code.empty_dir')}</Empty>
                        ) : (
                            <ul className="divide-y text-sm">
                                {baum.map((e) => (
                                    <li key={e.path} className="flex items-center gap-2 px-4 py-1.5">
                                        {e.type === 'dir' ? <Folder className="size-4 text-sky-600 dark:text-sky-400" /> : e.type === 'submodule' ? <FolderGit className="size-4" /> : <File className="size-4 text-muted-foreground" />}
                                        {e.type === 'submodule' ? (
                                            <span>{e.name}</span>
                                        ) : (
                                            <Link href={codeUrl(repo.name, ref, e.path)} className="hover:underline">
                                                {e.name}
                                            </Link>
                                        )}
                                        {e.type === 'file' && <span className="ml-auto text-xs text-muted-foreground tabular-nums">{e.size < 1024 ? `${e.size} B` : `${Math.round(e.size / 1024)} KB`}</span>}
                                    </li>
                                ))}
                            </ul>
                        )}
                    </Panel>
                )}

                {datei && (
                    <Panel
                        title={datei.path}
                        aside={
                            <div className="flex items-center gap-3 text-xs">
                                {datei.content !== undefined && (
                                    <label className="flex items-center gap-1">
                                        <input type="checkbox" checked={blameAn} onChange={(e) => setBlameAn(e.target.checked)} /> Blame
                                    </label>
                                )}
                                <a href={`/api/repos/${encodeURIComponent(repo.name)}/file?ref=${encodeURIComponent(ref)}&path=${encodeURIComponent(datei.path)}&raw=1`} className="underline">
                                    {t('code.download')}
                                </a>
                            </div>
                        }
                    >
                        {datei.content === undefined ? (
                            <Empty>{datei.too_large ? t('code.too_large') : t('code.binary')}</Empty>
                        ) : (
                            <div className="overflow-x-auto">
                                <table className="w-full font-mono text-xs">
                                    <tbody>
                                        {(blameAn && blame ? blame.map((b) => b.text) : datei.content.replace(/\n$/, '').split('\n')).map((z, i) => {
                                            const b = blameAn && blame ? blame[i] : null;
                                            const neu = b && (i === 0 || blame![i - 1].sha !== b.sha);
                                            return (
                                                <tr key={i} className={neu ? 'border-t' : ''}>
                                                    {blameAn && (
                                                        <td className="w-64 max-w-64 truncate px-2 align-top text-muted-foreground">
                                                            {neu && b ? (
                                                                <Link href={commitUrl(repo.name, b.sha)} className="hover:underline" title={b.title}>
                                                                    {short(b.sha)} {b.author}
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

                <Panel title={pfad ? t('code.history_of', { path: pfad }) : t('code.history')}>
                    {!historie || historie.length === 0 ? (
                        <Empty>{t('code.no_commits')}</Empty>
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
