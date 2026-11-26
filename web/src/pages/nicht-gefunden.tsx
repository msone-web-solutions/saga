import AuthRahmen from '@/components/auth-rahmen';
import { Head, Link } from '@/lib/inertia';

export default function NichtGefunden() {
    return (
        <AuthRahmen titel="Seite nicht gefunden" text="Diese Adresse gibt es in Saga nicht.">
            <Head title="Nicht gefunden" />
            <Link href="/" className="text-center text-sm underline">
                Zum Leitstand
            </Link>
        </AuthRahmen>
    );
}
