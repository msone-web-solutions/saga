import { Head, Link, router } from '@inertiajs/react';
import { Check, GitMerge, X } from 'lucide-react';
import type { FormEvent } from 'react';
import { useState } from 'react';
import { DiffView } from '@/components/saga/diff-view';
import { Empty, Hinweise, JobListe, LiveDot, Panel, SagaDown, StatusBadge } from '@/components/saga/parts';
import { Button } from '@/components/ui/button';
import { useSagaLive } from '@/hooks/use-saga-live';
import { senden } from '@/lib/api';
import { t, tr } from '@/lib/i18n';
import { usePage } from '@/lib/inertia';
import { commitUrl, short, when } from '@/lib/saga';
import { mrKlasse, mrStatus } from '@/pages/saga/mrs';
import type { MRAnsicht, SagaPage } from '@/types/saga';

export default function MRSeite({ stream, down, repo, ansicht }: SagaPage<{ repo: string; ansicht: MRAnsicht }>) {
    const live = useSagaLive(stream, down ? [] : ['ansicht']);
    const { auth } = usePage().props;
    const [text, setText] = useState('');
    const [meldung, setMeldung] = useState('');
    if (down || !ansicht || !repo) {
        return (
            <>
                <Head title={t('mr.head')} />
                <SagaDown />
            </>
        );
    }
    const { mr, head, pipeline } = ansicht;
    const landungen = ansicht.landings ?? [];
    const commits = ansicht.commits ?? [];
    // Kennung der Sitzung, wie der Server sie als Autor und Freigebenden einträgt
    // ("user:<name>"; ältere Einträge noch "nutzer:<name>").
    const name = auth.user?.name ?? '';
    const ichBin = (wer: string) => wer === `user:${name}` || wer === `nutzer:${name}`;
    const basis = `/api/repos/${encodeURIComponent(repo)}/mrs/${mr.nr}`;
    const tun = async (aktion: string, daten?: unknown) => {
        const r = await senden<{ error?: string }>(`${basis}/${aktion}`, daten ?? {});
        if (!r.ok) {
            setMeldung(r.daten.error || t('common.failed_status', { status: r.status }));
        } else {
            setMeldung('');
        }
        router.reload();
        return r.ok;
    };
    const kommentieren = async (e: FormEvent) => {
        e.preventDefault();
        if (await tun('comments', { text })) setText('');
    };
    const habeFreigegeben = mr.approvals.some((f) => ichBin(f.by) && f.sha === head);
    const offen = mr.status === 'open';
    return (
        <>
            <Head title={`!${mr.nr} ${mr.title}`} />
            <div className="flex flex-col gap-4 p-4">
                <div className="rounded-xl border bg-card p-4">
                    <div className="flex flex-wrap items-center justify-between gap-3">
                        <div className="flex min-w-0 flex-wrap items-baseline gap-2">
                            <span className={`text-sm font-medium ${mrKlasse[mr.status]}`}>{mrStatus(mr.status)}</span>
                            <h1 className="text-lg font-semibold">
                                !{mr.nr} {mr.title}
                            </h1>
                        </div>
                        <LiveDot live={live} />
                    </div>
                    <div className="mt-1 text-sm text-muted-foreground">
                        {tr('mr.meta', {
                            branch: <code>{mr.branch}</code>,
                            target: <code>{mr.target}</code>,
                            author: mr.author,
                            when: when(mr.created),
                            head: head ? (
                                <Link href={commitUrl(repo, head)} className="font-mono hover:underline">
                                    {short(head)}
                                </Link>
                            ) : (
                                t('mr.branch_deleted')
                            ),
                        })}
                    </div>
                    {mr.text && <p className="mt-3 text-sm whitespace-pre-wrap">{mr.text}</p>}
                    <div className="mt-4 flex flex-wrap items-center gap-2">
                        <span className="text-sm">
                            {t('mr.approvals', { valid: ansicht.approvals_valid })}
                            {ansicht.approvals_required > 0 ? t('mr.approvals_of', { n: ansicht.approvals_required }) : ''}
                        </span>
                        {mr.approvals.map((f) => (
                            <span key={f.by} className={`rounded-full border px-2 py-0.5 text-xs ${f.sha === head ? 'text-emerald-600 dark:text-emerald-400' : 'text-muted-foreground line-through'}`} title={f.sha === head ? t('mr.approval_current') : t('mr.approval_old')}>
                                {f.by}
                            </span>
                        ))}
                        <span className="grow" />
                        {offen && !ichBin(mr.author) && !habeFreigegeben && (
                            <Button size="sm" variant="outline" onClick={() => tun('approve')}>
                                <Check /> {t('mr.approve')}
                            </Button>
                        )}
                        {offen && habeFreigegeben && (
                            <Button size="sm" variant="ghost" onClick={() => tun('unapprove')}>
                                {t('mr.unapprove')}
                            </Button>
                        )}
                        {offen && (
                            <Button size="sm" onClick={() => tun('land')} disabled={ansicht.approvals_valid < ansicht.approvals_required}>
                                <GitMerge /> {t('mr.land')}
                            </Button>
                        )}
                        {offen && (
                            <Button size="sm" variant="ghost" onClick={() => tun('close')}>
                                <X /> {t('mr.close')}
                            </Button>
                        )}
                        {mr.status === 'closed' && (
                            <Button size="sm" variant="outline" onClick={() => tun('reopen')}>
                                {t('mr.reopen')}
                            </Button>
                        )}
                    </div>
                    {meldung && <p className="mt-2 text-sm text-red-600 dark:text-red-400">{meldung}</p>}
                </div>

                <Panel title={t('mr.pipeline_and_landings')}>
                    <div className="px-4 py-3">
                        {pipeline ? (
                            <>
                                <div className="flex items-center gap-2 text-sm">
                                    <StatusBadge status={pipeline.status} /> {tr('mr.pipeline_on', { id: pipeline.id, ref: <code>{pipeline.ref}</code> })}
                                </div>
                                <JobListe jobs={pipeline.jobs} />
                                <Hinweise hinweise={pipeline.notes} />
                            </>
                        ) : (
                            <p className="text-sm text-muted-foreground">{t('mr.no_pipeline')}</p>
                        )}
                        {landungen.length > 0 && (
                            <ul className="mt-3 flex flex-col gap-1 text-xs">
                                {landungen.map((l) => (
                                    <li key={l.id}>
                                        {l.id}: <StatusBadge status={l.status === 'landed' ? 'landed' : l.status === 'failed' ? 'failed' : 'running'} /> {l.note}
                                    </li>
                                ))}
                            </ul>
                        )}
                    </div>
                </Panel>

                <Panel title={t('mr.commits', { n: commits.length })}>
                    {commits.length === 0 ? (
                        <Empty>{t('mr.no_commits', { target: mr.target })}</Empty>
                    ) : (
                        <ul className="divide-y text-sm">
                            {commits.map((c) => (
                                <li key={c.sha} className="flex gap-3 px-4 py-2">
                                    <Link href={commitUrl(repo, c.sha)} className="font-mono text-xs hover:underline">
                                        {short(c.sha)}
                                    </Link>
                                    <span className="min-w-0 flex-1 truncate">{c.subject}</span>
                                    <span className="text-xs text-muted-foreground">{c.author}</span>
                                </li>
                            ))}
                        </ul>
                    )}
                </Panel>

                <Panel title={t('mr.discussion', { n: mr.comments.length })}>
                    <ul className="divide-y">
                        {mr.comments.map((k) => (
                            <li key={k.id} className="px-4 py-3 text-sm">
                                <div className="text-xs text-muted-foreground">
                                    {k.by} · {when(k.time)}
                                    {k.file ? ` · ${k.file}${k.line ? `:${k.line}` : ''}` : ''}
                                    {k.sha && k.sha !== head ? t('mr.on_sha', { sha: short(k.sha) }) : ''}
                                </div>
                                <p className="mt-1 whitespace-pre-wrap">{k.text}</p>
                            </li>
                        ))}
                    </ul>
                    <form onSubmit={kommentieren} className="flex flex-col gap-2 border-t p-4">
                        <label htmlFor="mr-kommentar" className="text-sm">
                            {t('mr.comment')}
                        </label>
                        <textarea id="mr-kommentar" rows={3} required value={text} onChange={(e) => setText(e.target.value)} className="rounded-md border bg-transparent p-2 text-sm" />
                        <Button type="submit" size="sm" variant="outline" className="self-start">
                            {t('mr.submit_comment')}
                        </Button>
                    </form>
                </Panel>

                <DiffView diff={ansicht.diff} />
            </div>
        </>
    );
}
