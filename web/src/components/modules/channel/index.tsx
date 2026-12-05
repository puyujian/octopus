'use client';

import { lazy, Suspense, useCallback, useDeferredValue, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslations } from 'next-intl';
import { useChannelList } from '@/api/endpoints/channel';
import { Card } from './Card';
import { useSearchStore, useToolbarViewOptionsStore } from '@/components/modules/toolbar';
import { cn } from '@/lib/utils';
import { VirtualizedGrid, type VirtualizedGridHandle } from '@/components/common/VirtualizedGrid';
import { AnimatePresence, motion } from 'motion/react';
import {
    isChannelJumpTarget,
    type ChannelJumpTarget,
    type PendingJump,
    useJumpStore,
} from '@/stores/jump';
import { useChannelTabStore } from './tab-store';
import { useIsMobile } from '@/hooks/use-mobile';

const SiteChannelSection = lazy(() =>
    import('@/components/modules/site-channel').then((m) => ({ default: m.SiteChannelSection }))
);

type ChannelPendingJump = PendingJump & { target: ChannelJumpTarget };

export function Channel() {
    const t = useTranslations('channel');
    const isMobile = useIsMobile();
    const activeTab = useChannelTabStore((s) => s.activeTab);

    useEffect(() => {
        useChannelTabStore.getState().hydrateTab();
    }, []);
    const { data: channelsData, isLoading, error } = useChannelList({
        enabled: activeTab === 'manual',
    });
    const pendingJump = useJumpStore((state) => state.pending);
    const clearPending = useJumpStore((state) => state.clearPending);
    const pageKey = 'channel' as const;
    const rawSearchTerm = useSearchStore((s) => s.getSearchTerm(pageKey));
    const searchTerm = useDeferredValue(rawSearchTerm);
    const layout = useToolbarViewOptionsStore((s) => s.getLayout(pageKey));
    const sortField = useToolbarViewOptionsStore((s) => s.getSortField(pageKey));
    const sortOrder = useToolbarViewOptionsStore((s) => s.getSortOrder(pageKey));
    const [highlightedChannelId, setHighlightedChannelId] = useState<number | null>(null);
    const gridRef = useRef<VirtualizedGridHandle | null>(null);
    const channelCardRefs = useRef<Map<number, HTMLDivElement>>(new Map());
    const flashTimerRef = useRef<number | null>(null);

    const pendingChannelJump = pendingJump && isChannelJumpTarget(pendingJump.target)
        ? pendingJump as ChannelPendingJump
        : null;
    const targetedChannelId = pendingChannelJump?.target.channelId ?? null;

    useEffect(() => {
        return () => {
            if (flashTimerRef.current !== null) {
                window.clearTimeout(flashTimerRef.current);
            }
        };
    }, []);

    const setChannelCardRef = useCallback((channelId: number, node: HTMLDivElement | null) => {
        const refs = channelCardRefs.current;
        if (node) {
            refs.set(channelId, node);
            return;
        }
        refs.delete(channelId);
    }, []);

    const flashChannelCard = useCallback((channelId: number) => {
        if (flashTimerRef.current !== null) {
            window.clearTimeout(flashTimerRef.current);
        }
        setHighlightedChannelId(channelId);
        flashTimerRef.current = window.setTimeout(() => {
            setHighlightedChannelId((current) => (current === channelId ? null : current));
            flashTimerRef.current = null;
        }, 1800);
    }, []);

    const sortedChannels = useMemo(() => {
        if (!channelsData) return [];
        return [...channelsData].sort((a, b) => {
            const diff = sortField === 'name'
                ? a.raw.name.localeCompare(b.raw.name)
                : a.raw.id - b.raw.id;
            return sortOrder === 'asc' ? diff : -diff;
        });
    }, [channelsData, sortField, sortOrder]);

    const visibleChannels = useMemo(() => {
        const term = searchTerm.toLowerCase().trim();

        return sortedChannels.filter((channel) => {
            if (channel.raw.id === targetedChannelId) {
                return true;
            }

            if (term && !channel.raw.name.toLowerCase().includes(term)) {
                return false;
            }

            return true;
        });
    }, [sortedChannels, searchTerm, targetedChannelId]);

    const visibleManualChannels = useMemo(
        () => visibleChannels.filter((channel) => !channel.raw.managed),
        [visibleChannels],
    );

    const targetedManagedChannel = useMemo(
        () => visibleChannels.find((channel) => channel.raw.id === targetedChannelId && channel.raw.managed) ?? null,
        [visibleChannels, targetedChannelId],
    );

    useEffect(() => {
        if (!pendingChannelJump) return;
        if (activeTab !== 'manual') return;

        const channelId = pendingChannelJump.target.channelId;
        const manualIndex = visibleManualChannels.findIndex((item) => item.raw.id === channelId);
        const existsInManual = manualIndex >= 0;
        const existsInTargetedManaged = targetedManagedChannel?.raw.id === channelId;

        if (!existsInManual && !existsInTargetedManaged) {
            return;
        }

        // 首次定位使用 auto，避免动态测量虚拟列表在 smooth 滚动中途停在错误偏移处
        if (existsInManual) {
            gridRef.current?.scrollToIndex(manualIndex, { align: 'center', behavior: 'auto' });
        }

        let cancelled = false;
        let rafId = 0;
        let attempts = 0;
        const MAX_WAIT_FRAMES = 30;

        const tryFocusMountedCard = () => {
            if (cancelled) return;
            const node = channelCardRefs.current.get(channelId);
            if (node) {
                node.scrollIntoView({ behavior: 'smooth', block: 'center' });
                flashChannelCard(channelId);
                clearPending(pendingChannelJump.requestId);
                return;
            }
            attempts += 1;
            if (attempts >= MAX_WAIT_FRAMES) {
                return;
            }
            if (existsInManual && attempts % 5 === 0) {
                gridRef.current?.scrollToIndex(manualIndex, { align: 'center', behavior: 'auto' });
            }
            rafId = window.requestAnimationFrame(tryFocusMountedCard);
        };

        rafId = window.requestAnimationFrame(tryFocusMountedCard);

        return () => {
            cancelled = true;
            window.cancelAnimationFrame(rafId);
        };
    }, [pendingChannelJump, clearPending, flashChannelCard, visibleManualChannels, targetedManagedChannel, activeTab]);

    const renderChannelCard = useCallback((item: NonNullable<typeof channelsData>[number]) => (
        <div
            ref={(node) => setChannelCardRef(item.raw.id, node)}
            className={cn(
                'rounded-[1.75rem] transition-all',
                highlightedChannelId === item.raw.id && 'ring-2 ring-primary/35 ring-offset-2 ring-offset-background',
            )}
        >
            <Card channel={item.raw} stats={item.formatted} layout={layout} />
        </div>
    ), [highlightedChannelId, layout, setChannelCardRef]);

    const getChannelItemKey = useCallback(
        (item: NonNullable<typeof channelsData>[number]) => `channel-${item.raw.id}`,
        [],
    );

    const manualColumnCompute = useCallback((width: number) => {
        if (layout === 'list') return 1;
        const MIN_CARD_WIDTH = 320;
        const GUTTER = 16;
        const cols = Math.floor((width + GUTTER) / (MIN_CARD_WIDTH + GUTTER));
        return Math.max(1, Math.min(6, cols));
    }, [layout]);

    const manualHeader = targetedManagedChannel ? (
        <section className="space-y-3 px-1 pb-4">
            <div>
                <div className="text-sm font-semibold">{t('manual.targetedManagedTitle')}</div>
                <div className="text-xs text-muted-foreground">
                    {t('manual.targetedManagedDescription')}
                </div>
            </div>
            {renderChannelCard(targetedManagedChannel)}
        </section>
    ) : undefined;

    const manualFooter = isLoading ? (
        <div className={cn('grid gap-4', layout === 'list' ? 'grid-cols-1' : 'md:grid-cols-2 lg:grid-cols-3')}>
            {Array.from({ length: layout === 'list' ? 2 : 3 }).map((_, index) => (
                <div key={index} className="h-56 animate-pulse rounded-3xl border border-border/70 bg-muted/40" />
            ))}
        </div>
    ) : error ? (
        <div className="rounded-3xl border border-destructive/30 bg-destructive/10 px-4 py-6 text-sm text-destructive">
            {t('manual.loadFailed', { message: error.message })}
        </div>
    ) : visibleManualChannels.length === 0 && !targetedManagedChannel ? (
        <div className="rounded-3xl border border-border/70 bg-card/70 px-4 py-8 text-center text-sm text-muted-foreground">
            {t('manual.empty')}
        </div>
    ) : null;

    const siteChannelFallback = (
        <div className={cn('grid gap-4', layout === 'list' ? 'grid-cols-1' : 'md:grid-cols-2 lg:grid-cols-3')}>
            {Array.from({ length: layout === 'list' ? 2 : 3 }).map((_, index) => (
                <div key={index} className="h-56 animate-pulse rounded-3xl border border-border/70 bg-muted/40" />
            ))}
        </div>
    );

    return (
        <div className="flex h-full min-h-0 flex-col">
            <div className="relative flex-1 min-h-0">
                <AnimatePresence mode={isMobile ? 'sync' : 'wait'} initial={false}>
                    <motion.div
                        key={activeTab}
                        initial={isMobile ? false : { opacity: 0, y: 6 }}
                        animate={{ opacity: 1, y: 0 }}
                        exit={isMobile ? { opacity: 1 } : { opacity: 0, y: -4 }}
                        transition={{ duration: isMobile ? 0 : 0.18, ease: [0.4, 0, 0.2, 1] }}
                        className="absolute inset-0 flex flex-col min-h-0"
                    >
                        {activeTab === 'site' ? (
                            <Suspense fallback={siteChannelFallback}>
                                <SiteChannelSection
                                    searchTerm={searchTerm}
                                    sortField={sortField}
                                    sortOrder={sortOrder}
                                    layout={layout}
                                />
                            </Suspense>
                        ) : (
                            <VirtualizedGrid
                                gridRef={gridRef}
                                items={visibleManualChannels}
                                layout={layout}
                                columns={manualColumnCompute}
                                estimateItemHeight={isMobile ? 204 : 216}
                                gap={isMobile ? 12 : 16}
                                header={manualHeader}
                                footer={manualFooter}
                                getItemKey={getChannelItemKey}
                                renderItem={renderChannelCard}
                            />
                        )}
                    </motion.div>
                </AnimatePresence>
            </div>
        </div>
    );
}
