import { t } from '@/lib/i18n';

/** „Ein Werkzeug von msone“ mit dem msone-Logo; eingeklappt bleibt nur der Verlauf als Linie. */
export function MsoneSignatur() {
    return (
        <a
            href="https://msone.cloud"
            target="_blank"
            rel="noopener"
            aria-label={t('brand.link')}
            className="group/msone flex flex-col gap-2 rounded-lg px-2 py-3 text-xs text-ink-3 transition-colors hover:text-ink-2 group-data-[collapsible=icon]:px-0"
        >
            <span className="marken-linie w-14 origin-left scale-x-50 transition-transform duration-300 group-hover/msone:scale-x-100 motion-reduce:transition-none group-data-[collapsible=icon]:mx-auto group-data-[collapsible=icon]:w-6 group-data-[collapsible=icon]:scale-x-100" />
            <span className="group-data-[collapsible=icon]:hidden">{t('brand.by')}</span>
            <img src="/msone-logo.svg" alt="" width={104} height={32} className="h-6 w-auto self-start group-data-[collapsible=icon]:hidden" />
        </a>
    );
}
