'use client';

import { Suspense, useDeferredValue } from 'react';
import { useTranslations } from 'next-intl';
import { CONTENT_MAP } from './config';
import { ErrorBoundary } from './error-boundary';
import type { NavItem } from '@/components/modules/navbar/nav-store';

export function ContentLoader({ activeRoute }: { activeRoute: NavItem }) {
    const t = useTranslations('common');
    // 先响应导航，保留已显示的内容，直到下一页的代码就绪。
    const route = useDeferredValue(activeRoute);
    const pending = route !== activeRoute;
    const Component = CONTENT_MAP[route];

    if (!Component) {
        return (
            <div className="flex items-center justify-center h-64">
                <p className="text-muted-foreground">Route not found: {route}</p>
            </div>
        );
    }

    return (
        <div
            className="min-h-0 flex-1 aria-busy:opacity-60 aria-busy:transition-opacity aria-busy:delay-150"
            aria-busy={pending}
            inert={pending}
        >
            <Suspense fallback={
                <div className="flex items-center justify-center h-64">
                    <div className="animate-pulse text-muted-foreground">{t('loading')}</div>
                </div>
            }>
                <ErrorBoundary key={route} errorTitle={t('errorBoundary.title')} retryLabel={t('retry')}>
                    <div className="octo-page-enter h-full">
                        <Component />
                    </div>
                </ErrorBoundary>
            </Suspense>
        </div>
    );
}
