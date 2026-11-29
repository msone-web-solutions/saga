import { Head, Link, router } from '@inertiajs/react';
import { GitPullRequest } from 'lucide-react';
import type { FormEvent } from 'react';
import { useState } from 'react';
import { Empty, Panel, SagaDown } from '@/components/saga/parts';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { senden } from '@/lib/api';
import { mrStatusText, t, tr } from '@/lib/i18n';
import { when } from '@/lib/saga';
import type { MergeRequest, Repo, RepoEinstellung, SagaPage } from '@/types/saga';

export const mrStatus = (status: string): string => mrStatusText(status);
export const mrKlasse: Record<string, string> = {
    open: 'text-sky-600 dark:text-sky-400',
    landed: 'text-emerald-600 dark:text-emerald-400',
    closed: 'text-muted-foreground',
};

export default function MRs({ down, repo, mrs, einstellung }: SagaPage<{ repo: Repo; mrs: MergeRequest[]; einstellung: RepoEinstellung }>) {
    const [branch, setBranch] = useState('');
    const [titel, setTitel] = useState('');
    const [text, setText] = useState('');
    const [fehler, setFehler] = useState('');
    const [freigaben, setFreigaben] = useState(String(einstellung?.approvals ?? 0));
    const [nurMR, setNurMR] = useState(!!einstellung?.mr_required);
    const [mails, setMails] = useState((einstellung?.mails ?? []).join(', '));
    if (down || !repo || !mrs) {
        return (
            <>
                <Head title={t('repo.mrs')} />
                <SagaDown />
            </>
        );
    }
    const branches = repo.branches.map((b) => b.name).filter((b) => b !== 'main' && !mrs.some((m) => m.branch === b && m.status === 'open'));
    const anlegen = async (e: FormEvent) => {
        e.preventDefault();
        const r = await senden<{ nr: number }>(`/api/repos/${encodeURIComponent(repo.name)}/mrs`, { branch, title: titel, text });
        if (!r.ok) {
            setFehler(t('mrs.create_failed', { status: r.status }));
            return;
        }
        router.visit(`/repos/${encodeURIComponent(repo.name)}/mrs/${r.daten.nr}`);
    };
    const regelnSpeichern = async (e: FormEvent) => {
        e.preventDefault();
        const liste = mails
            .split(/[\s,;]+/)
            .map((m) => m.trim())
            .filter(Boolean);
        const r = await senden<{ error?: string }>(
            `/api/repos/${encodeURIComponent(repo.name)}/settings`,
            { approvals: Number(freigaben), mr_required: nurMR, mails: liste },
            'PUT',
        );
        setFehler(r.ok ? t('mrs.rules_saved') : r.status === 403 ? t('mrs.rules_admin') : r.daten?.error || t('mrs.save_failed', { status: r.status }));
    };
    return (
        <>
            <Head title={`${t('repo.mrs')} · ${repo.name}`} />
            <div className="flex flex-col gap-4 p-4">
                <div className="flex flex-wrap items-baseline gap-3">
                    <h1 className="text-lg font-semibold">{t('repo.mrs')}</h1>
                    <Link href={`/repos/${encodeURIComponent(repo.name)}`} className="text-sm text-muted-foreground hover:underline">
                        {repo.name}
                    </Link>
                </div>
                <Panel title={t('mrs.all')}>
                    {mrs.length === 0 ? (
                        <Empty>{t('mrs.empty')}</Empty>
                    ) : (
                        <ul className="divide-y">
                            {mrs.map((m) => (
                                <li key={m.id} className="flex flex-wrap items-baseline gap-x-3 gap-y-1 px-4 py-3">
                                    <GitPullRequest className={`size-4 self-center ${mrKlasse[m.status]}`} />
                                    <Link href={`/repos/${encodeURIComponent(repo.name)}/mrs/${m.nr}`} className="font-medium hover:underline">
                                        !{m.nr} {m.title}
                                    </Link>
                                    <span className={`text-xs ${mrKlasse[m.status]}`}>{mrStatus(m.status)}</span>
                                    <code className="text-xs">{m.branch}</code>
                                    <span className="ml-auto text-xs text-muted-foreground">
                                        {m.author} · {when(m.created)} · {t('mrs.comments', { n: m.comments.length })}
                                    </span>
                                </li>
                            ))}
                        </ul>
                    )}
                </Panel>
                <div className="grid gap-4 lg:grid-cols-2">
                    <Panel title={t('mrs.new')}>
                        <form onSubmit={anlegen} className="flex flex-col gap-3 p-4">
                            <div className="grid gap-1.5">
                                <Label htmlFor="mr-branch">{t('repo.branch')}</Label>
                                <select id="mr-branch" required value={branch} onChange={(e) => setBranch(e.target.value)} className="h-9 rounded-md border bg-transparent px-2 text-sm">
                                    <option value="">{t('mrs.choose_branch')}</option>
                                    {branches.map((b) => (
                                        <option key={b}>{b}</option>
                                    ))}
                                </select>
                            </div>
                            <div className="grid gap-1.5">
                                <Label htmlFor="mr-titel">{t('mrs.title')}</Label>
                                <Input id="mr-titel" required maxLength={200} value={titel} onChange={(e) => setTitel(e.target.value)} />
                            </div>
                            <div className="grid gap-1.5">
                                <Label htmlFor="mr-text">{t('mrs.description')}</Label>
                                <textarea id="mr-text" rows={4} value={text} onChange={(e) => setText(e.target.value)} className="rounded-md border bg-transparent p-2 text-sm" />
                            </div>
                            <Button type="submit" className="self-start">
                                {t('mrs.create')}
                            </Button>
                        </form>
                    </Panel>
                    <Panel title={t('mrs.rules')}>
                        <form onSubmit={regelnSpeichern} className="flex flex-col gap-3 p-4 text-sm">
                            <div className="grid gap-1.5">
                                <Label htmlFor="regel-freigaben">{t('mrs.rule_approvals')}</Label>
                                <Input id="regel-freigaben" type="number" min={0} max={10} value={freigaben} onChange={(e) => setFreigaben(e.target.value)} className="w-24" />
                            </div>
                            <label className="flex items-center gap-2">
                                <input type="checkbox" checked={nurMR} onChange={(e) => setNurMR(e.target.checked)} />
                                <span>{tr('mrs.rule_mr_required', { cmd: <code>saga land</code> })}</span>
                            </label>
                            <div className="grid gap-1.5">
                                <Label htmlFor="regel-mails">{t('mrs.rule_mails')}</Label>
                                <Input id="regel-mails" type="text" inputMode="email" value={mails} onChange={(e) => setMails(e.target.value)} placeholder={t('mrs.rule_mails_placeholder')} />
                            </div>
                            <Button type="submit" variant="outline" className="self-start">
                                {t('mrs.save_rules')}
                            </Button>
                        </form>
                    </Panel>
                </div>
                {fehler && <p className="text-sm" role="status">{fehler}</p>}
            </div>
        </>
    );
}
