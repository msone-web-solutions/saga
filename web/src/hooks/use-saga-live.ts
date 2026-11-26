import { router } from '@inertiajs/react';
import { useEffect, useState } from 'react';

/**
 * Hält eine Seite aktuell: hört auf Sagas Ereignisstrom und lädt bei jedem
 * Ereignis nur die genannten Props neu. Ist der Strom nicht erreichbar,
 * fragt die Seite alle drei Sekunden nach.
 */
export function useSagaLive(stream: string | null, only: string[]): boolean {
    const [live, setLive] = useState(false);
    const key = only.join(',');

    useEffect(() => {
        // Ohne Angabe wird die ganze Seite neu geladen (z. B. solange Saga nicht erreichbar ist).
        const props = key === '' ? undefined : key.split(',');
        let debounce: number | undefined;
        let poll: number | undefined;
        let source: EventSource | null = null;

        const reload = () => {
            window.clearTimeout(debounce);
            debounce = window.setTimeout(() => router.reload(props ? { only: props } : {}), 150);
        };
        const startPoll = () => {
            poll ??= window.setInterval(() => router.reload(props ? { only: props } : {}), 3000);
        };
        const stopPoll = () => {
            window.clearInterval(poll);
            poll = undefined;
        };

        if (stream) {
            source = new EventSource(`${stream}/api/events`);
            source.onopen = () => {
                setLive(true);
                stopPoll();
                reload();
            };
            source.onmessage = reload;
            source.onerror = () => {
                setLive(false);
                startPoll();
            };
        } else {
            startPoll();
        }

        return () => {
            source?.close();
            stopPoll();
            window.clearTimeout(debounce);
        };
    }, [stream, key]);

    return live;
}
