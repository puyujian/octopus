'use client';

import { useEffect, useState, useSyncExternalStore, type ReactNode } from 'react';
import { NextIntlClientProvider } from 'next-intl';
import { useSettingStore, type Locale } from '@/stores/setting';
import { registerLocaleErrorMessages } from '@/api/error-i18n';
import zhHansMessages from '@/locales/zh_hans.json';

type LocaleMessages = typeof zhHansMessages;

const localeLoaders: Record<Locale, () => Promise<{ default: LocaleMessages }>> = {
    zh_hans: async () => ({ default: zhHansMessages }),
    zh_hant: () => import('@/locales/zh_hant.json'),
    en: () => import('@/locales/en.json'),
};

// next-intl 要求 BCP 47 标签（连字符 + 大小写），store 里的下划线形式需要映射。
export const LOCALE_BCP47: Record<Locale, string> = {
    zh_hans: 'zh-Hans',
    zh_hant: 'zh-Hant',
    en: 'en',
};

const emptySubscribe = () => () => {};
const getServerTimeZone = () => 'Asia/Shanghai';
const getClientTimeZone = () => {
    try {
        return Intl.DateTimeFormat().resolvedOptions().timeZone || 'Asia/Shanghai';
    } catch {
        return 'Asia/Shanghai';
    }
};

export function LocaleProvider({ children }: { children: ReactNode }) {
    const locale = useSettingStore((state) => state.locale);
    const [loadedLocales, setLoadedLocales] = useState<Partial<Record<Locale, LocaleMessages>>>({
        zh_hans: zhHansMessages,
    });
    const timeZone = useSyncExternalStore(emptySubscribe, getClientTimeZone, getServerTimeZone);

    const activeLocale: Locale = loadedLocales[locale] ? locale : 'zh_hans';
    const messages = loadedLocales[locale] ?? zhHansMessages;

    useEffect(() => {
        document.documentElement.lang = LOCALE_BCP47[locale] || 'zh-Hans';

        const cached = loadedLocales[locale];
        if (cached) {
            registerLocaleErrorMessages(locale, cached.errors);
            return;
        }

        let cancelled = false;
        localeLoaders[locale]()
            .then((mod) => {
                if (cancelled) return;
                registerLocaleErrorMessages(locale, mod.default.errors);
                setLoadedLocales((prev) => ({
                    ...prev,
                    [locale]: mod.default,
                }));
            })
            .catch(() => {
                // 加载失败时保持当前语言包，不阻断页面
            });

        return () => {
            cancelled = true;
        };
    }, [locale, loadedLocales]);

    return (
        <NextIntlClientProvider
            locale={LOCALE_BCP47[activeLocale]}
            messages={messages}
            timeZone={timeZone}
        >
            {children}
        </NextIntlClientProvider>
    );
}
