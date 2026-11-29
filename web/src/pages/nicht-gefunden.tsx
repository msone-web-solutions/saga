import AuthRahmen from '@/components/auth-rahmen';
import { t } from '@/lib/i18n';
import { Head, Link } from '@/lib/inertia';

export default function NichtGefunden() {
    return (
        <AuthRahmen titel={t('notfound.title')} text={t('notfound.text')}>
            <Head title={t('notfound.head')} />
            <Link href="/" className="text-center text-sm underline">
                {t('notfound.back')}
            </Link>
        </AuthRahmen>
    );
}
