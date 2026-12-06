'use client';

import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import {
    useLogs,
    useLogSiteActionTargets,
    type LogKeywordMode,
    type LogKeywordScope,
    type RelayLog,
} from '@/api/endpoints/log';
import { useUpdateSiteChannelModelDisabled } from '@/api/endpoints/site-channel';
import {
    ActiveLogCard,
    LogCard,
    LogDetailDialog,
    makeDisableTargetKey,
    type LogSiteActionTarget,
} from './Item';
import { AlertCircle, ChevronDown, ChevronUp, FileText, Loader2, Wifi, WifiOff } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { VirtualizedGrid } from '@/components/common/VirtualizedGrid';
import { useSearchStore } from '@/components/modules/toolbar';
import { useToolbarViewOptionsStore } from '@/components/modules/toolbar/view-options-store';
import { useIsMobile } from '@/hooks/use-mobile';
import { useLogUIStore } from './ui-store';
import { groupLogRows } from './stack';
import { toast } from '@/components/common/Toast';
import { Button } from '@/components/ui/button';
import {
    AlertDialog,
    AlertDialogAction,
    AlertDialogCancel,
    AlertDialogContent,
    AlertDialogDescription,
    AlertDialogFooter,
    AlertDialogHeader,
    AlertDialogTitle,
} from '@/components/ui/alert-dialog';

type LogFilters = {
    keyword: string;
    keywordMode: LogKeywordMode;
    keywordScope: LogKeywordScope;
    channelIds: number[];
    startTime?: number;
    endTime?: number;
};

type LogRow = ReturnType<typeof groupLogRows>[number];

const LOG_PAGE_SIZE = 20;
const LOG_LIST_COLUMNS = { default: 1 } as const;

function getLogRowKey(row: LogRow) {
    return `log-${row.log.id}`;
}

function useDebouncedValue<T>(value: T, delay = 200) {
    const [debounced, setDebounced] = useState(value);
    useEffect(() => {
        const handle = setTimeout(() => setDebounced(value), delay);
        return () => clearTimeout(handle);
    }, [value, delay]);
    return debounced;
}

function filtersActive(filters: LogFilters) {
    return (
        !!filters.keyword.trim() ||
        filters.channelIds.length > 0 ||
        !!filters.startTime ||
        !!filters.endTime
    );
}

/**
 * 日志页面组件
 * - 初始加载 pageSize 条历史日志
 * - SSE 实时推送新日志（无过滤时，与分页层解耦合并）
 * - 过滤模式使用 cursor 分页，滚动加载更多
 * - 单实例 LogDetailDialog 与行级 memo 化，保障移动端顺滑滚动
 */
export function Log() {
    const t = useTranslations('log');
    const tCommon = useTranslations('common');
    const isMobile = useIsMobile();
    const queryClient = useQueryClient();
    const pageKey = 'log' as const;
    const searchTerm = useSearchStore((s) => s.getSearchTerm(pageKey));
    const refreshRequestId = useLogUIStore((s) => s.refreshRequestId);
    const setRefreshing = useLogUIStore((s) => s.setRefreshing);
    const lastHandledRefreshRequestIdRef = useRef(refreshRequestId);
    const logDateRange = useToolbarViewOptionsStore((s) => s.logDateRange);
    const logChannelIds = useToolbarViewOptionsStore((s) => s.logChannelIds);
    const logKeywordMode = useToolbarViewOptionsStore((s) => s.logKeywordMode);
    const logKeywordScope = useToolbarViewOptionsStore((s) => s.logKeywordScope);
    const filters = useMemo<LogFilters>(() => ({
        keyword: searchTerm,
        keywordMode: logKeywordMode,
        keywordScope: logKeywordScope,
        channelIds: logChannelIds,
        startTime: logDateRange.start,
        endTime: logDateRange.end,
    }), [logDateRange.end, logDateRange.start, logChannelIds, searchTerm, logKeywordMode, logKeywordScope]);
    const debouncedFilters = useDebouncedValue(filters, 200);
    const filterMode = filtersActive(debouncedFilters);
    const logFilters = useMemo(() => ({
        keyword: debouncedFilters.keyword.trim() || undefined,
        keyword_mode: debouncedFilters.keyword.trim() ? debouncedFilters.keywordMode : undefined,
        keyword_scope: debouncedFilters.keyword.trim() ? debouncedFilters.keywordScope : undefined,
        channel_ids: debouncedFilters.channelIds.length > 0 ? debouncedFilters.channelIds : undefined,
        start_time: debouncedFilters.startTime,
        end_time: debouncedFilters.endTime,
    }), [debouncedFilters]);

    const liveLogsQuery = useLogs({ pageSize: LOG_PAGE_SIZE, filters: logFilters, mode: filterMode ? 'paged' : 'stream' });
    const logs = liveLogsQuery.logs;
    const hasMore = liveLogsQuery.hasMore;
    const isLoading = liveLogsQuery.isLoading;
    const isLoadingMore = liveLogsQuery.isLoadingMore;
    const isFetchNextPageError = liveLogsQuery.isFetchNextPageError;
    const loadMore = liveLogsQuery.loadMore;
    const warning = liveLogsQuery.warning;
    const queryError = liveLogsQuery.queryError;
    const isConnected = liveLogsQuery.isConnected;
    const sseError = liveLogsQuery.error;

    // 页面级单实例日志详情弹窗状态（保持 snapshot 避免关闭动画期间闪白）
    const [detailDialogOpen, setDetailDialogOpen] = useState(false);
    const [selectedLogSnapshot, setSelectedLogSnapshot] = useState<RelayLog | null>(null);
    const lastFocusedLogButtonRef = useRef<HTMLButtonElement | null>(null);
    const selectedLog = useMemo(() => {
        if (!selectedLogSnapshot) return null;
        return logs.find((item) => item.id === selectedLogSnapshot.id) ?? selectedLogSnapshot;
    }, [logs, selectedLogSnapshot]);

    const handleSelectLog = useCallback((log: RelayLog, triggerEl?: HTMLButtonElement | null) => {
        lastFocusedLogButtonRef.current = triggerEl ?? null;
        setSelectedLogSnapshot(log);
        setDetailDialogOpen(true);
    }, []);

    const handleDetailDialogOpenChange = useCallback((open: boolean) => {
        setDetailDialogOpen(open);
    }, []);

    // 仅在打开日志详情时按需查询其站点禁用目标，避免列表滚动分页期间高频请求与全量重渲染
    const selectedLogIds = useMemo(
        () => (detailDialogOpen && selectedLog ? [selectedLog.id] : []),
        [detailDialogOpen, selectedLog],
    );
    const siteActionTargetsQuery = useLogSiteActionTargets(selectedLogIds, detailDialogOpen && selectedLog !== null);
    const selectedSiteTargets = selectedLog
        ? (siteActionTargetsQuery.data?.[selectedLog.id] ?? null)
        : null;

    // 页面级单实例站点模型禁用确认弹窗
    const disableMutation = useUpdateSiteChannelModelDisabled();
    const [confirmDisableOpen, setConfirmDisableOpen] = useState(false);
    const [activeDisableTarget, setActiveDisableTarget] = useState<LogSiteActionTarget | null>(null);
    const [pendingDisableKey, setPendingDisableKey] = useState<string | null>(null);

    const handleRequestDisableTarget = useCallback((target: LogSiteActionTarget) => {
        if (!target.can_disable_model || target.model_disabled) return;
        setActiveDisableTarget(target);
        setConfirmDisableOpen(true);
    }, []);

    const handleConfirmDisableOpenChange = useCallback((open: boolean) => {
        if (!open && disableMutation.isPending) return;
        setConfirmDisableOpen(open);
        if (!open) {
            setActiveDisableTarget(null);
        }
    }, [disableMutation.isPending]);

    const confirmDisableModel = useCallback(() => {
        if (!activeDisableTarget || !activeDisableTarget.can_disable_model || activeDisableTarget.model_disabled) return;

        const target = activeDisableTarget;
        const targetKey = makeDisableTargetKey(target);
        setPendingDisableKey(targetKey);

        disableMutation.mutate(
            {
                siteId: target.site_id,
                accountId: target.account_id,
                payload: [
                    {
                        group_key: target.group_key,
                        model_name: target.model_name,
                        disabled: true,
                    },
                ],
            },
            {
                onSuccess: () => {
                    setConfirmDisableOpen(false);
                    setActiveDisableTarget(null);
                    queryClient.invalidateQueries({ queryKey: ['logs', 'site-action-targets'] });
                    toast.success(t('card.disableModelSuccess', { group: target.group_name, model: target.model_name }));
                },
                onError: (error) => {
                    toast.error(error instanceof Error ? error.message : tCommon('error'));
                },
                onSettled: () => {
                    setPendingDisableKey(null);
                },
            },
        );
    }, [activeDisableTarget, disableMutation, queryClient, t, tCommon]);

    const [expandedLogIDs, setExpandedLogIDs] = useState<ReadonlySet<number>>(() => new Set());
    const activeLogs = liveLogsQuery.activeLogs;
    const rows = useMemo<ReturnType<typeof groupLogRows>>(() => {
        const done = groupLogRows(logs, expandedLogIDs);
        if (!activeLogs.length) return done;
        const visible = new Set(logs.map((item) => item.id));
        const active = activeLogs.filter((item) => !visible.has(item.id))
            .sort((a, b) => b.time - a.time).map((log) => ({ log }));
        return [...active, ...done];
    }, [activeLogs, logs, expandedLogIDs]);

    const toggleStack = useCallback((ids: number[], expanded: boolean) => {
        setExpandedLogIDs((current) => {
            const next = new Set(current);
            for (const id of ids) {
                if (expanded) next.delete(id);
                else next.add(id);
            }
            return next;
        });
    }, []);

    const canManualLoadMore = hasMore && !isLoading && !isLoadingMore && logs.length > 0;
    const canAutoLoadMore = canManualLoadMore && !isFetchNextPageError;
    const handleReachEnd = useCallback(() => {
        if (!canAutoLoadMore) return;
        void loadMore();
    }, [canAutoLoadMore, loadMore]);
    const handleManualLoadMore = useCallback(() => {
        if (!canManualLoadMore) return;
        void loadMore();
    }, [canManualLoadMore, loadMore]);

    const refreshIdRef = useRef(0);
    const handleRefresh = useCallback(async () => {
        refreshIdRef.current += 1;
        const myId = refreshIdRef.current;
        setRefreshing(true);
        const startedAt = Date.now();
        try {
            await liveLogsQuery.refetch();
        } finally {
            const elapsed = Date.now() - startedAt;
            const remaining = Math.max(0, 500 - elapsed);
            setTimeout(() => {
                if (refreshIdRef.current === myId) setRefreshing(false);
            }, remaining);
        }
    }, [liveLogsQuery, setRefreshing]);

    useEffect(() => {
        if (refreshRequestId === lastHandledRefreshRequestIdRef.current) return;
        lastHandledRefreshRequestIdRef.current = refreshRequestId;
        void handleRefresh();
    }, [handleRefresh, refreshRequestId]);

    const renderLogRow = useCallback(({ log, stack }: LogRow) => (
        <div className="min-w-0">
            {log.pending ? (
                <ActiveLogCard log={log} />
            ) : (
                <LogCard log={log} onSelect={handleSelectLog} />
            )}
            {stack && (
                <button
                    type="button"
                    aria-expanded={stack.expanded}
                    onClick={() => toggleStack(stack.ids, stack.expanded)}
                    className="mt-1 inline-flex max-w-full items-center gap-1.5 rounded-md px-2 py-1 text-xs text-muted-foreground hover:bg-muted hover:text-foreground"
                >
                    {stack.expanded ? <ChevronUp className="size-3.5 shrink-0" /> : <ChevronDown className="size-3.5 shrink-0" />}
                    <span className="truncate">
                        {t(stack.expanded ? 'list.collapseFailures' : 'list.expandFailures', { count: stack.ids.length })}
                    </span>
                </button>
            )}
        </div>
    ), [handleSelectLog, t, toggleStack]);

    const footer = useMemo(() => {
        if (hasMore) {
            return (
                <div className="flex justify-center py-4">
                    {isLoadingMore ? (
                        <Loader2 className="h-6 w-6 animate-spin text-muted-foreground" />
                    ) : (
                        <button
                            type="button"
                            disabled={!canManualLoadMore}
                            onClick={handleManualLoadMore}
                            className="rounded-md px-3 py-1.5 text-sm text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
                        >
                            {isFetchNextPageError ? tCommon('retry') : t('list.loadMore')}
                        </button>
                    )}
                </div>
            );
        }
        if (logs.length > 0) {
            return (
                <div className="flex justify-center py-4">
                    <span className="text-sm text-muted-foreground">{t('list.noMore')}</span>
                </div>
            );
        }
        return null;
    }, [canManualLoadMore, handleManualLoadMore, hasMore, isFetchNextPageError, isLoadingMore, logs.length, t, tCommon]);

    return (
        <div className="flex h-full min-h-0 flex-col gap-2.5 sm:gap-3">
            {!filterMode && (
                <div className="flex items-center justify-between gap-2 px-1 text-xs text-muted-foreground">
                    <div className="inline-flex items-center gap-1.5">
                        {isConnected ? (
                            <>
                                <span className="relative flex size-2 shrink-0 items-center justify-center" aria-hidden="true">
                                    <span className="absolute inline-flex size-full animate-ping motion-reduce:animate-none rounded-full bg-emerald-400 opacity-60" />
                                    <span className="relative inline-flex size-1.5 rounded-full bg-emerald-500" />
                                </span>
                                <Wifi className="size-3.5 text-emerald-500" />
                                <span>{t('list.streamConnected')}</span>
                            </>
                        ) : (
                            <>
                                <span className="inline-flex size-1.5 shrink-0 animate-pulse motion-reduce:animate-none rounded-full bg-amber-500" aria-hidden="true" />
                                <WifiOff className="size-3.5 text-amber-500" />
                                <span>{sseError ? t('list.streamReconnecting') : t('list.streamConnecting')}</span>
                            </>
                        )}
                    </div>
                </div>
            )}
            {warning ? (
                <div className="rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-300">
                    {warning}
                </div>
            ) : null}
            <div className="relative min-h-0 flex-1">
                {isLoading && rows.length === 0 ? (
                    <div className="space-y-3 sm:space-y-4">
                        {Array.from({ length: 5 }).map((_, index) => (
                            <div
                                key={index}
                                className="h-36 sm:h-32 animate-pulse rounded-2xl sm:rounded-3xl border border-border/70 bg-muted/40"
                            />
                        ))}
                    </div>
                ) : queryError && rows.length === 0 ? (
                    <div className="flex flex-col items-center justify-center gap-3 rounded-2xl sm:rounded-3xl border border-destructive/30 bg-destructive/10 px-4 py-10 text-center">
                        <AlertCircle className="size-6 text-destructive" />
                        <p className="text-sm text-destructive">
                            {queryError instanceof Error ? queryError.message : t('list.loadFailed')}
                        </p>
                        <Button type="button" variant="outline" size="sm" onClick={() => void handleRefresh()}>
                            {tCommon('retry')}
                        </Button>
                    </div>
                ) : rows.length === 0 ? (
                    <div className="flex flex-col items-center justify-center gap-2 rounded-2xl sm:rounded-3xl border border-border/70 bg-card/70 px-4 py-12 text-center text-muted-foreground">
                        <FileText className="size-7 opacity-50" />
                        <p className="text-sm">{filterMode ? t('list.emptyFiltered') : t('list.empty')}</p>
                    </div>
                ) : (
                    <VirtualizedGrid
                        items={rows}
                        layout="list"
                        columns={LOG_LIST_COLUMNS}
                        estimateItemHeight={isMobile ? 176 : 136}
                        gap={isMobile ? 12 : 16}
                        overscan={isMobile ? 4 : 6}
                        getItemKey={getLogRowKey}
                        renderItem={renderLogRow}
                        footer={footer}
                        onReachEnd={handleReachEnd}
                        reachEndEnabled={canAutoLoadMore}
                        reachEndOffset={2}
                    />
                )}
            </div>

            <LogDetailDialog
                log={selectedLog}
                open={detailDialogOpen}
                onOpenChange={handleDetailDialogOpenChange}
                returnFocusRef={lastFocusedLogButtonRef}
                siteTargets={selectedSiteTargets}
                pendingDisableKey={pendingDisableKey}
                onRequestDisableTarget={handleRequestDisableTarget}
            />

            {activeDisableTarget?.can_disable_model ? (
                <AlertDialog open={confirmDisableOpen} onOpenChange={handleConfirmDisableOpenChange}>
                    <AlertDialogContent>
                        <AlertDialogHeader>
                            <AlertDialogTitle>{t('card.confirmDisableTitle')}</AlertDialogTitle>
                            <AlertDialogDescription>
                                {t('card.confirmDisableDescription', {
                                    site: activeDisableTarget.site_name,
                                    account: activeDisableTarget.account_name,
                                    group: activeDisableTarget.group_name,
                                    model: activeDisableTarget.model_name,
                                })}
                            </AlertDialogDescription>
                        </AlertDialogHeader>
                        <AlertDialogFooter>
                            <AlertDialogCancel disabled={disableMutation.isPending}>{tCommon('cancel')}</AlertDialogCancel>
                            <AlertDialogAction
                                onClick={confirmDisableModel}
                                disabled={disableMutation.isPending}
                                className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
                            >
                                {disableMutation.isPending ? t('card.disabling') : t('card.confirmDisableAction')}
                            </AlertDialogAction>
                        </AlertDialogFooter>
                    </AlertDialogContent>
                </AlertDialog>
            ) : null}
        </div>
    );
}
