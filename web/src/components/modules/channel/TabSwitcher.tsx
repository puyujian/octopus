'use client';

import { useEffect, useMemo } from 'react';
import { useTranslations } from 'next-intl';
import { motion } from 'motion/react';
import { useChannelList } from '@/api/endpoints/channel';
import { useSiteChannelList } from '@/api/endpoints/site-channel';
import { SPRING } from '@/lib/animations/fluid-transitions';
import { cn } from '@/lib/utils';
import { useChannelTabStore, type ChannelTab } from './tab-store';

const TABS: { value: ChannelTab; key: 'site' | 'manual' }[] = [
    { value: 'site', key: 'site' },
    { value: 'manual', key: 'manual' },
];

type Props = { className?: string };

export function ChannelTabSwitcher({ className }: Props) {
    const t = useTranslations('channel.tabs');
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
                'md:flex md:w-auto md:items-center md:gap-5 md:rounded-none md:bg-transparent md:p-0',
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
                            'relative flex items-center justify-center gap-1.5 rounded-lg py-1.5 text-xs font-medium transition-colors active:scale-[0.97]',
                            'md:inline-flex md:items-center md:rounded-none md:py-1.5 md:text-sm md:active:scale-100',
                            active
                                ? 'text-foreground'
                                : 'text-muted-foreground hover:text-foreground',
                        )}
                    >
                        {active && (
                            <motion.span
                                layoutId="channel-tab-indicator"
                                className="absolute inset-0 rounded-lg bg-background shadow-xs md:inset-x-0 md:top-auto md:-bottom-px md:h-0.5 md:rounded-full md:bg-primary md:shadow-none"
                                transition={SPRING.snappy}
                            />
                        )}
                        <span className="relative z-10 truncate">{t(key)}</span>
                        <span
                            className={cn(
                                'relative z-10 text-[11px] md:text-xs tabular-nums transition-colors',
                                active ? 'text-primary font-semibold' : 'text-muted-foreground',
                            )}
                        >
                            {counts[value]}
                        </span>
                    </button>
                );
            })}
        </div>
    );
}
