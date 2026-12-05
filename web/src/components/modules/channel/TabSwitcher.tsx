'use client';

import { useEffect, useMemo } from 'react';
import { useTranslations } from 'next-intl';
import { motion } from 'motion/react';
import { useChannelList } from '@/api/endpoints/channel';
import { useSiteChannelList } from '@/api/endpoints/site-channel';
import { useIsMobile } from '@/hooks/use-mobile';
import { cn } from '@/lib/utils';
import { useChannelTabStore, type ChannelTab } from './tab-store';

const TABS: { value: ChannelTab; key: 'site' | 'manual' }[] = [
    { value: 'site', key: 'site' },
    { value: 'manual', key: 'manual' },
];

type Props = { className?: string };

export function ChannelTabSwitcher({ className }: Props) {
    const t = useTranslations('channel.tabs');
    const isMobile = useIsMobile();
    const activeTab = useChannelTabStore((s) => s.activeTab);
    const setActiveTab = useChannelTabStore((s) => s.setActiveTab);

    useEffect(() => {
        useChannelTabStore.getState().hydrateTab();
    }, []);

    const { data: channelsData } = useChannelList({
        refetchInterval: activeTab === 'manual' ? 30000 : false,
    });
    const { data: siteChannelsData } = useSiteChannelList({
        includeHistory: false,
        refetchInterval: activeTab === 'site' ? 30000 : false,
    });

    const counts = useMemo(
        () => ({
            site: (siteChannelsData ?? []).filter((card) => card.account_count > 0).length,
            manual: (channelsData ?? []).filter((c) => !c.raw.managed).length,
        }),
        [channelsData, siteChannelsData],
    );

    return (
        <div
            role="tablist"
            className={cn(
                'grid w-full grid-cols-2 items-center rounded-xl bg-muted/70 p-1',
                'md:flex md:w-auto md:items-baseline md:gap-5 md:rounded-none md:bg-transparent md:p-0',
                className,
            )}
        >
            {TABS.map(({ value, key }) => {
                const active = activeTab === value;
                return (
                    <button
                        key={value}
                        type="button"
                        role="tab"
                        aria-selected={active}
                        onClick={() => setActiveTab(value)}
                        className={cn(
                            'relative flex items-center justify-center gap-1.5 rounded-lg py-1.5 text-xs font-medium transition-colors',
                            'md:inline-flex md:items-baseline md:rounded-none md:py-0 md:pb-1 md:text-sm',
                            active
                                ? 'bg-background text-foreground shadow-xs md:bg-transparent md:shadow-none'
                                : 'text-muted-foreground hover:text-foreground',
                        )}
                    >
                        <span className="truncate">{t(key)}</span>
                        <span
                            className={cn(
                                'text-[11px] md:text-xs tabular-nums transition-colors',
                                active ? 'text-primary font-semibold' : 'text-muted-foreground',
                            )}
                        >
                            {counts[value]}
                        </span>
                        {!isMobile && active && (
                            <motion.span
                                layoutId="channel-tab-underline"
                                className="hidden md:block absolute -bottom-px left-0 right-0 h-0.5 rounded-full bg-primary"
                                transition={{ type: 'spring', stiffness: 320, damping: 30, mass: 0.8 }}
                            />
                        )}
                    </button>
                );
            })}
        </div>
    );
}
