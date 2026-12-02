import './../../../apps/web/src/app/globals.css';
import '../css/app.css';
import { createInertiaApp, router, usePage } from '@inertiajs/react';
import type { ReactNode } from 'react';
import { IntlProvider } from 'use-intl';
import { Provider } from '@/components/ui/provider';
import { Toaster } from '@/components/ui/toaster';
import de from '../../../apps/web/messages/de.json';
import en from '../../../apps/web/messages/en.json';

function Layout({ children }: { children: ReactNode }) {
    const { locale } = usePage<{ locale: 'de' | 'en' }>().props;
    return (
        <Provider>
            <IntlProvider locale={locale} messages={locale === 'de' ? de : en}>
                {children}
                <Toaster />
            </IntlProvider>
        </Provider>
    );
}

void createInertiaApp({
    serverHead: true,
    layout: () => Layout,
});

if (import.meta.env.DEV) {
    document.addEventListener('laravel:restarted', (event) => {
        event.preventDefault();
        router.reload();
    });
}
