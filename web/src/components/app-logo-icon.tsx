import { cn } from '@/lib/utils';

// Das Saga-Zeichen: zwei Bänder, die sich trennen und wieder zusammenlaufen.
export default function AppLogoIcon({ className }: { className?: string }) {
    return <img src="/saga-icon.svg" alt="" className={cn('object-contain', className)} />;
}
