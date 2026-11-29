import { useEffect, useRef, useState } from 'react';
import { t } from '@/lib/i18n';

/**
 * Zeigt das Log eines Jobs. Läuft der Job noch, liest die Ansicht direkt aus
 * Sagas Strom mit; sonst (oder wenn der Strom ausfällt) zeigt sie den Stand vom Server.
 */
export function LogView({ stream, jobId, initial, follow }: { stream: string | null; jobId: string; initial: string; follow: boolean }) {
    const [streamed, setStreamed] = useState<string | null>(null);
    const box = useRef<HTMLPreElement>(null);
    const stick = useRef(true);

    useEffect(() => {
        if (!stream || !follow) {
            return;
        }

        let text = '';
        const source = new EventSource(`${stream}/api/jobs/${jobId}/log?follow=1`);
        source.onmessage = (e) => {
            text += JSON.parse(e.data) as string;
            setStreamed(text);
        };
        source.addEventListener('end', () => source.close());
        source.onerror = () => source.close();

        return () => source.close();
    }, [stream, jobId, follow]);

    // Der Stand vom Server ist nach dem Ende vollständig; währenddessen gewinnt der längere.
    const text = streamed !== null && streamed.length >= initial.length ? streamed : initial;

    useEffect(() => {
        const el = box.current;

        if (el && stick.current) {
            el.scrollTop = el.scrollHeight;
        }
    }, [text]);

    return (
        <pre
            ref={box}
            onScroll={(e) => {
                const el = e.currentTarget;
                stick.current = el.scrollTop + el.clientHeight >= el.scrollHeight - 40;
            }}
            className="h-[65vh] min-h-80 overflow-auto bg-zinc-950 p-4 font-mono text-xs leading-5 break-words whitespace-pre-wrap text-zinc-100"
        >
            {text || t('log.empty')}
        </pre>
    );
}
