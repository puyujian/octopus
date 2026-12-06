'use client';

import { useChannelList } from '@/api/endpoints/channel';
import { useMemo, useState } from 'react';
import { motion } from 'motion/react';
import { useTranslations } from 'next-intl';
import { ChevronDown, TrendingUp } from 'lucide-react';
import { Tabs, TabsList, TabsTrigger } from '@/components/animate-ui/components/animate/tabs';
import { useHomeViewStore, type RankSortMode } from '@/components/modules/home/store';
import { useIsMobile } from '@/hooks/use-mobile';
import { EASING } from '@/lib/animations/fluid-transitions';
import { cn } from '@/lib/utils';

type ChannelData = NonNullable<ReturnType<typeof useChannelList>['data']>[number];

const MOBILE_INITIAL_COUNT = 5;

function getMedalEmoji(rank: number): string {
    switch (rank) {
        case 1: return '🥇';
        case 2: return '🥈';
        case 3: return '🥉';
        default: return '';
    }
}

export function Rank({ hideNames = false }: { hideNames?: boolean }) {
    const { data: channelData } = useChannelList();
    const t = useTranslations('home.rank');
    const isMobile = useIsMobile();
    const rankSortMode = useHomeViewStore((state) => state.rankSortMode);
    const setRankSortMode = useHomeViewStore((state) => state.setRankSortMode);
    const [expanded, setExpanded] = useState(false);

    // 仅排序并渲染当前激活维度，避免三份榜单同时挂载消耗移动端内存与渲染帧
    const activeChannels = useMemo<ChannelData[]>(() => {
        if (!channelData) return [];
        const list = [...channelData];
        if (rankSortMode === 'count') {
            list.sort((a, b) => b.formatted.request_count.raw - a.formatted.request_count.raw);
        } else if (rankSortMode === 'tokens') {
            list.sort((a, b) => b.formatted.total_token.raw - a.formatted.total_token.raw);
        } else {
            list.sort((a, b) => b.formatted.total_cost.raw - a.formatted.total_cost.raw);
        }
        return list;
    }, [channelData, rankSortMode]);

    const hasMoreOnMobile = isMobile && activeChannels.length > MOBILE_INITIAL_COUNT;
    const displayChannels = hasMoreOnMobile && !expanded
        ? activeChannels.slice(0, MOBILE_INITIAL_COUNT)
        : activeChannels;

    return (
        <div className="rounded-2xl sm:rounded-3xl bg-card text-card-foreground border-border border shadow-sm p-4">
            <Tabs value={rankSortMode} onValueChange={(value) => setRankSortMode(value as RankSortMode)}>
                <div className="flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
                    <h3 className="font-semibold text-base">{t('title')}</h3>
                    <TabsList className="grid w-full grid-cols-3 sm:inline-flex sm:w-auto">
                        <TabsTrigger value="cost" className="px-2 text-xs sm:px-3 sm:text-sm">{t('sortByCost')}</TabsTrigger>
                        <TabsTrigger value="count" className="px-2 text-xs sm:px-3 sm:text-sm">{t('sortByCount')}</TabsTrigger>
                        <TabsTrigger value="tokens" className="px-2 text-xs sm:px-3 sm:text-sm">{t('sortByTokens')}</TabsTrigger>
                    </TabsList>
                </div>

                <div className="mt-3">
                    {activeChannels.length === 0 ? (
                        <div className="flex flex-col items-center justify-center py-8 text-muted-foreground">
                            <TrendingUp className="w-12 h-12 mb-3 opacity-30" />
                            <p className="text-sm">{t('noData')}</p>
                        </div>
                    ) : (
                        <>
                            <motion.div
                                key={rankSortMode}
                                initial={{ opacity: 0, y: 6 }}
                                animate={{ opacity: 1, y: 0 }}
                                transition={{ duration: 0.2, ease: EASING.easeOutExpo }}
                                className="space-y-1.5 sm:space-y-3 md:max-h-[300px] md:overflow-y-auto"
                            >
                                {displayChannels.map((channel, index) => {
                                    const rank = index + 1;
                                    const medal = getMedalEmoji(rank);

                                    return (
                                        <div
                                            key={channel.raw.id}
                                            className="flex items-center gap-2.5 sm:gap-3 p-2.5 sm:p-3 rounded-xl sm:rounded-2xl hover:bg-accent/5 transition-colors"
                                        >
                                            <div className="w-7 h-7 sm:w-8 sm:h-8 rounded-lg flex items-center justify-center font-bold text-base sm:text-lg shrink-0 tabular-nums">
                                                {medal || rank}
                                            </div>

                                            <div className="flex-1 min-w-0">
                                                <p className="font-medium text-sm truncate">
                                                    {hideNames ? `${t('hiddenChannel')} ${rank}` : channel.raw.name}
                                                </p>
                                                {rankSortMode === 'count' && (() => {
                                                    const successCount = channel.formatted.request_success.raw;
                                                    const failedCount = channel.formatted.request_failed.raw;
                                                    const totalCount = successCount + failedCount;
                                                    const successRate = totalCount > 0 ? (successCount / totalCount) * 100 : 0;

                                                    return (
                                                        <div className="flex items-center gap-1 text-xs text-muted-foreground mt-0.5 sm:mt-1 tabular-nums">
                                                            <span>{t('successRate')}:</span>
                                                            <span>{successRate.toFixed(1)}%</span>
                                                        </div>
                                                    );
                                                })()}
                                            </div>

                                            <div className="flex items-center gap-1 text-right shrink-0 tabular-nums">
                                                {rankSortMode === 'count' ? (
                                                    <div className="flex items-center gap-1 text-sm font-medium">
                                                        <span className="text-accent">
                                                            {channel.formatted.request_success.formatted.value}
                                                            <span className="text-xs text-muted-foreground">
                                                                {channel.formatted.request_success.formatted.unit}
                                                            </span>
                                                        </span>
                                                        <span className="text-muted-foreground/40 font-light">/</span>
                                                        <span className="text-destructive">
                                                            {channel.formatted.request_failed.formatted.value}
                                                            <span className="text-xs text-muted-foreground">
                                                                {channel.formatted.request_failed.formatted.unit}
                                                            </span>
                                                        </span>
                                                    </div>
                                                ) : rankSortMode === 'tokens' ? (
                                                    <span className="font-semibold text-sm sm:text-base">
                                                        {channel.formatted.total_token.formatted.value}
                                                        <span className="text-xs text-muted-foreground">
                                                            {channel.formatted.total_token.formatted.unit}
                                                        </span>
                                                    </span>
                                                ) : (
                                                    <span className="font-semibold text-sm sm:text-base">
                                                        {channel.formatted.total_cost.formatted.value}
                                                        <span className="text-xs text-muted-foreground">
                                                            {channel.formatted.total_cost.formatted.unit}
                                                        </span>
                                                    </span>
                                                )}
                                            </div>
                                        </div>
                                    );
                                })}
                            </motion.div>
                            {hasMoreOnMobile && (
                                <button
                                    type="button"
                                    aria-expanded={expanded}
                                    onClick={() => setExpanded((prev) => !prev)}
                                    className="mt-2 flex w-full items-center justify-center gap-1.5 rounded-xl border border-border/60 bg-muted/30 py-2 text-xs font-medium text-muted-foreground hover:text-foreground transition-[color,background-color,transform] duration-150 active:scale-[0.98]"
                                >
                                    <ChevronDown
                                        className={cn(
                                            'size-3.5 transition-transform duration-200',
                                            expanded && 'rotate-180',
                                        )}
                                    />
                                    <span>
                                        {expanded
                                            ? t('collapse')
                                            : t('showMore', { count: activeChannels.length - MOBILE_INITIAL_COUNT })}
                                    </span>
                                </button>
                            )}
                        </>
                    )}
                </div>
            </Tabs>
        </div>
    );
}
