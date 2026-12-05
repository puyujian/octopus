import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { apiClient, API_BASE_URL } from '../client';
import { logger } from '@/lib/logger';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

/**
 * 尝试状态
 */
export type AttemptStatus = 'success' | 'failed' | 'circuit_break' | 'skipped' | 'running';

export type RelayLogWSMode = 'fresh' | 'continuation' | 'replay';

export type RelayLogWSExecMode = 'passthrough' | 'transform';

export type RelayLogWSRecovery = 'reconnect' | 'replay' | 'downgrade';

/**
 * 单次渠道尝试信息
 */
export interface ChannelAttempt {
    channel_id: number;
    channel_key_id?: number;
    key_remark?: string;
    channel_name: string;
    model_name: string;
    attempt_num: number;    // 第几次尝试
    status: AttemptStatus;
    duration: number;       // 耗时(毫秒)
    sticky?: boolean;
    msg?: string;
}

/**
 * 日志数据
 */
export interface LogSiteActionTarget {
    site_id: number;
    site_name: string;
    account_id: number;
    account_name: string;
    group_key: string;
    group_name: string;
    model_name: string;
    model_disabled: boolean;
    can_disable_model: boolean;
    channel_id: number;
    channel_name: string;
}

export interface LogSiteActionTargets {
    attempt_targets: Array<LogSiteActionTarget | null>;
    legacy_error_target?: LogSiteActionTarget | null;
}

export interface RelayLog {
    id: number;
    pending?: boolean;
    live_chars?: number;
    time: number;                // 时间戳
    request_model_name: string;  // 请求模型名称
    request_api_key_name?: string; // 请求使用的 API Key 名称
    channel: number;             // 实际使用的渠道ID
    channel_name: string;        // 渠道名称
    actual_model_name: string;   // 实际使用模型名称
    reasoning_effort?: string | null; // 最终发送到上游的思考强度/配置
    input_tokens: number;        // 输入Token
    transport_input_tokens?: number | null; // 实际发送到上游请求体的 Token 估算
    bill_input_tokens?: number | null; // 按常规输入价格计费的 Token
    cache_read_tokens?: number | null; // 从缓存读取的 Token
    cache_write_tokens?: number | null; // 写入缓存的 Token
    output_tokens: number;       // 输出Token
    ftut: number;                // 首字时间(毫秒)
    use_time: number;            // 总用时(毫秒)
    cost: number;                // 消耗费用
    request_content: string;     // 请求内容
    response_content: string;    // 响应内容
    error: string;               // 错误信息
    success?: boolean;
    attempts?: ChannelAttempt[]; // 所有尝试记录
    total_attempts?: number;     // 总尝试次数
    used_ws?: boolean;           // 是否使用了上游WebSocket
    ws_mode?: RelayLogWSMode | null; // 上游 WebSocket 会话模式
    ws_exec_mode?: RelayLogWSExecMode | null; // 上游 WebSocket 事件处理方式
    ws_recovery?: RelayLogWSRecovery | null; // 本次请求触发的恢复动作
    tps?: number | null;         // 生成阶段 Token/s
}

export type LogStatusFilter = 'all' | 'success' | 'error';

/**
 * 日志列表查询参数
 */
export type LogKeywordScope = 'default' | 'content';
export type LogKeywordMode = 'default' | 'prefix' | 'exact' | 'contains';
export type LogPaginationMode = 'cursor' | 'page';

export interface LogCursor {
    time: number;
    id: number;
}

export interface LogListParams {
    page?: number;
    page_size?: number;
    limit?: number;
    before_time?: number;
    before_id?: number;
    start_time?: number;
    end_time?: number;
    channel_ids?: number[];
    status?: LogStatusFilter;
    keyword?: string;
    keyword_scope?: LogKeywordScope;
    keyword_mode?: LogKeywordMode;
    pagination?: LogPaginationMode;
    include_content?: boolean;
    with_total?: boolean;
    enabled?: boolean;
}

export interface UseLogsOptions {
    pageSize?: number;
    filters?: Omit<LogListParams, 'page' | 'page_size'>;
    mode?: 'stream' | 'paged';
}

const MAX_LIVE_LOGS = 500;
const SSE_BATCH_FLUSH_MS = 150;

const logFiltersKey = (filters?: UseLogsOptions['filters']) => ({
    start_time: filters?.start_time ?? null,
    end_time: filters?.end_time ?? null,
    channel_ids: filters?.channel_ids?.filter((id) => id > 0).sort((a, b) => a - b) ?? [],
    status: filters?.status && filters.status !== 'all' ? filters.status : 'all',
    keyword: filters?.keyword?.trim() ?? '',
    keyword_scope: filters?.keyword_scope ?? 'default',
    keyword_mode: filters?.keyword_mode ?? 'default',
});

function appendLogListParams(params: URLSearchParams, filters?: UseLogsOptions['filters']) {
    if (filters?.start_time) params.set('start_time', String(filters.start_time));
    if (filters?.end_time) params.set('end_time', String(filters.end_time));
    const channelIds = filters?.channel_ids?.filter((id) => id > 0) ?? [];
    if (channelIds.length > 0) params.set('channel_ids', channelIds.join(','));
    if (filters?.status && filters.status !== 'all') params.set('status', filters.status);
    const keyword = filters?.keyword?.trim();
    if (keyword) params.set('keyword', keyword);
    if (filters?.keyword_scope && filters.keyword_scope !== 'default') params.set('keyword_scope', filters.keyword_scope);
    if (filters?.keyword_mode && filters.keyword_mode !== 'default') params.set('keyword_mode', filters.keyword_mode);
}

export interface LogPageResponse {
    logs: RelayLog[];
    total: number;
    has_more?: boolean;
    next_cursor?: LogCursor | null;
    search_mode?: string;
    warning?: string;
}

export function useLogPage(params: LogListParams) {
    const page = params.page ?? 1;
    const pageSize = params.page_size ?? 20;
    const filters = logFiltersKey(params);

    return useQuery({
        queryKey: ['logs', 'page', pageSize, page, filters],
        queryFn: async ({ signal }): Promise<LogPageResponse> => {
            const search = new URLSearchParams();
            search.set('page', String(page));
            search.set('page_size', String(pageSize));
            search.set('include_content', String(params.include_content ?? false));
            search.set('with_total', String(params.with_total ?? true));
            appendLogListParams(search, params);
            const result = await apiClient.get<{ logs: RelayLog[] | null; total: number; has_more?: boolean; next_cursor?: LogCursor | null; warning?: string; search_mode?: string } | null>(
                `/api/v1/log/list?${search.toString()}`,
                undefined,
                { signal },
            );
            return {
                logs: result?.logs ?? [],
                total: result?.total ?? 0,
                has_more: result?.has_more ?? false,
                next_cursor: result?.next_cursor ?? null,
                warning: result?.warning,
                search_mode: result?.search_mode,
            };
        },
        placeholderData: keepPreviousData,
        staleTime: 0,
        refetchOnMount: 'always',
        refetchOnWindowFocus: false,
        enabled: params.enabled ?? true,
    });
}

export async function getLogDetail(id: number): Promise<RelayLog> {
    return apiClient.get<RelayLog>(`/api/v1/log/${id}`);
}

const SITE_ACTION_TARGETS_STORE_KEY = ['logs', 'site-action-targets', 'store'] as const;

/**
 * 增量拉取日志对应的站点操作目标：
 * 只向后端请求尚未缓存的新增日志 ID 并合并到 React Query 累积缓存中，
 * 避免实时日志流每新增一条就全量重复请求全部已加载 ID。
 */
export function useLogSiteActionTargets(ids: number[], enabled = true) {
    const queryClient = useQueryClient();

    const storeQuery = useQuery<Record<number, LogSiteActionTargets | null>>({
        queryKey: SITE_ACTION_TARGETS_STORE_KEY,
        queryFn: () => ({}),
        initialData: () => ({}),
        staleTime: Infinity,
        refetchOnWindowFocus: false,
        refetchOnMount: true,
    });

    const stableIds = useMemo(
        () => Array.from(new Set(ids.filter((id) => id > 0))).sort((a, b) => a - b),
        [ids],
    );

    const store = storeQuery.data;
    const missingIds = useMemo(() => {
        if (!enabled) return [] as number[];
        return stableIds.filter((id) => !Object.prototype.hasOwnProperty.call(store, id));
    }, [stableIds, enabled, store]);

    const deltaQuery = useQuery({
        queryKey: ['logs', 'site-action-targets', 'delta', missingIds],
        queryFn: async ({ signal }) => {
            if (missingIds.length === 0) return {} as Record<number, LogSiteActionTargets>;
            const chunkSize = 100;
            const chunks: number[][] = [];
            for (let i = 0; i < missingIds.length; i += chunkSize) {
                chunks.push(missingIds.slice(i, i + chunkSize));
            }
            const results = await Promise.all(
                chunks.map((chunk) =>
                    apiClient.get<Record<number, LogSiteActionTargets>>(
                        `/api/v1/log/site-action-targets?ids=${chunk.join(',')}`,
                        undefined,
                        { signal },
                    ),
                ),
            );
            const merged = Object.assign({}, ...results) as Record<number, LogSiteActionTargets>;
            queryClient.setQueryData<Record<number, LogSiteActionTargets | null>>(
                SITE_ACTION_TARGETS_STORE_KEY,
                (prev = {}) => {
                    const next: Record<number, LogSiteActionTargets | null> = { ...prev };
                    for (const id of missingIds) {
                        next[id] = merged[id] ?? null;
                    }
                    const keys = Object.keys(next);
                    if (keys.length > 2000) {
                        const keep = new Set(stableIds.map(String));
                        for (const k of keys) {
                            if (!keep.has(k)) delete next[Number(k)];
                        }
                    }
                    return next;
                },
            );
            return merged;
        },
        enabled: enabled && missingIds.length > 0,
        staleTime: 0,
        gcTime: 0,
        refetchOnWindowFocus: false,
    });

    const data = useMemo(() => {
        const next: Record<number, LogSiteActionTargets> = {};
        for (const id of stableIds) {
            const val = store[id];
            if (val) next[id] = val;
        }
        return next;
    }, [stableIds, store]);

    return {
        data,
        isLoading: deltaQuery.isLoading,
        isFetching: deltaQuery.isFetching,
        error: deltaQuery.error,
    };
}

export function useCancelLogRequest() {
    return useMutation({
        mutationFn: (id: number) => apiClient.post<null>(`/api/v1/log/cancel/${id}`, {}),
    });
}

export function useClearLogs() {
    const queryClient = useQueryClient();

    return useMutation({
        mutationFn: async () => {
            return apiClient.delete<null>('/api/v1/log/clear');
        },
        onSuccess: () => {
            logger.log('日志清空成功');
            queryClient.invalidateQueries({ queryKey: ['logs'] });
        },
        onError: (error) => {
            logger.error('日志清空失败:', error);
        },
    });
}

const logsInfiniteQueryKey = (pageSize: number, filters?: UseLogsOptions['filters']) =>
    ['logs', 'infinite', pageSize, logFiltersKey(filters)] as const;

/**
 * 日志管理 Hook
 * 实时层（SSE liveLogs 批量缓冲）与分页历史层（useInfiniteQuery）解耦合并：
 * - 不在 setQueryData 中触发 invalidateQueries 副作用
 * - 不截断分页页数组导致 next_cursor 翻页空洞
 * - 高频 SSE 消息按 150ms 批处理合并，减少重渲染
 */
export function useLogs(options: UseLogsOptions = {}) {
    const { pageSize = 20, filters, mode = 'stream' } = options;
    const streamEnabled = mode === 'stream';

    const [isConnected, setIsConnected] = useState(false);
    const [activeLogs, setActiveLogs] = useState<RelayLog[]>([]);
    const [liveState, setLiveState] = useState<{ scope: string; items: RelayLog[] }>({ scope: '', items: [] });
    const [error, setError] = useState<Error | null>(null);
    const eventSourceRef = useRef<EventSource | null>(null);

    const queryClient = useQueryClient();
    const filtersSignature = useMemo(() => JSON.stringify(logFiltersKey(filters)), [filters]);
    const liveScope = `${streamEnabled}:${pageSize}:${filtersSignature}`;
    const liveLogs = useMemo(
        () => (liveState.scope === liveScope ? liveState.items : []),
        [liveState, liveScope],
    );

    type CursorPage = { logs: RelayLog[]; next_cursor?: LogCursor | null; has_more: boolean; warning?: string; search_mode?: string };

    const logsQuery = useInfiniteQuery({
        queryKey: logsInfiniteQueryKey(pageSize, filters),
        initialPageParam: null as LogCursor | null,
        queryFn: async ({ pageParam, signal }) => {
            const params = new URLSearchParams();
            params.set('limit', String(pageSize));
            params.set('with_total', 'false');
            params.set('include_content', 'false');
            params.set('pagination', 'cursor');
            if (pageParam?.time && pageParam?.id) {
                params.set('before_time', String(pageParam.time));
                params.set('before_id', String(pageParam.id));
            }
            appendLogListParams(params, filters);
            const result = await apiClient.get<{ logs: RelayLog[] | null; has_more?: boolean; next_cursor?: LogCursor | null; warning?: string; search_mode?: string } | null>(
                `/api/v1/log/list?${params.toString()}`,
                undefined,
                { signal },
            );
            return {
                logs: result?.logs ?? [],
                has_more: result?.has_more ?? false,
                next_cursor: result?.next_cursor ?? null,
                warning: result?.warning,
                search_mode: result?.search_mode,
            } satisfies CursorPage;
        },
        getNextPageParam: (lastPage) => {
            if (!lastPage?.has_more) return undefined;
            return lastPage.next_cursor ?? undefined;
        },
        staleTime: 0,
        refetchOnMount: 'always',
        refetchOnWindowFocus: false,
    });

    const logs = useMemo(() => {
        const pages = logsQuery.data?.pages ?? [];
        const seen = new Set<number>();
        const merged: RelayLog[] = [];

        if (streamEnabled) {
            for (const log of liveLogs) {
                if (seen.has(log.id)) continue;
                seen.add(log.id);
                merged.push(log);
            }
        }

        for (const page of pages) {
            for (const log of page.logs) {
                if (seen.has(log.id)) continue;
                seen.add(log.id);
                merged.push(log);
            }
        }

        merged.sort((a, b) => b.time - a.time || b.id - a.id);
        return merged;
    }, [logsQuery.data, liveLogs, streamEnabled]);

    const loadMore = useCallback(async () => {
        if (!logsQuery.hasNextPage) return;
        if (logsQuery.isFetchingNextPage) return;

        try {
            await logsQuery.fetchNextPage();
        } catch (e) {
            logger.error('加载更多日志失败:', e);
        }
    }, [logsQuery]);

    useEffect(() => {
        if (!streamEnabled) {
            eventSourceRef.current?.close();
            eventSourceRef.current = null;
            return;
        }

        let cancelled = false;
        let pausedForHidden = typeof document !== 'undefined' && document.hidden;
        let connectGen = 0;
        let tokenAbortController: AbortController | null = null;
        let retryTimer: ReturnType<typeof setTimeout> | null = null;
        let flushTimer: ReturnType<typeof setTimeout> | null = null;
        let retryAttempt = 0;
        const pendingLogs: RelayLog[] = [];

        const clearTimers = () => {
            if (retryTimer) {
                clearTimeout(retryTimer);
                retryTimer = null;
            }
            if (flushTimer) {
                clearTimeout(flushTimer);
                flushTimer = null;
            }
        };

        const abortPendingTokenRequest = () => {
            if (tokenAbortController) {
                tokenAbortController.abort();
                tokenAbortController = null;
            }
        };

        const closeActiveEventSource = () => {
            const activeSource = eventSourceRef.current;
            eventSourceRef.current = null;
            activeSource?.close();
        };

        const flushPendingLogs = () => {
            flushTimer = null;
            if (cancelled || pausedForHidden || pendingLogs.length === 0) return;
            const batch = pendingLogs.splice(0, pendingLogs.length);
            const batchIds = new Set(batch.map((item) => item.id));

            setActiveLogs((active) => {
                if (active.length === 0) return active;
                const filtered = active.filter((item) => !batchIds.has(item.id));
                return filtered.length === active.length ? active : filtered;
            });

            setLiveState((prev) => {
                const prevItems = prev.scope === liveScope ? prev.items : [];
                const next: RelayLog[] = [];
                const seen = new Set<number>();
                for (let i = batch.length - 1; i >= 0; i -= 1) {
                    const item = batch[i];
                    if (seen.has(item.id)) continue;
                    seen.add(item.id);
                    next.push(item);
                }
                for (const item of prevItems) {
                    if (seen.has(item.id)) continue;
                    seen.add(item.id);
                    next.push(item);
                    if (next.length >= MAX_LIVE_LOGS) break;
                }
                return { scope: liveScope, items: next };
            });
        };

        const scheduleFlush = () => {
            if (flushTimer !== null) return;
            flushTimer = setTimeout(flushPendingLogs, SSE_BATCH_FLUSH_MS);
        };

        const scheduleReconnect = (expectedGen: number) => {
            if (cancelled || pausedForHidden || expectedGen !== connectGen) return;
            if (retryTimer) clearTimeout(retryTimer);
            const delay = Math.min(30000, 1000 * 2 ** retryAttempt);
            retryAttempt += 1;
            retryTimer = setTimeout(() => {
                retryTimer = null;
                if (cancelled || pausedForHidden || expectedGen !== connectGen) return;
                connect(true);
            }, delay);
        };

        const connect = async (isReconnect = false) => {
            if (cancelled || pausedForHidden) return;
            connectGen += 1;
            const myGen = connectGen;
            if (retryTimer) {
                clearTimeout(retryTimer);
                retryTimer = null;
            }
            abortPendingTokenRequest();
            closeActiveEventSource();

            const controller = new AbortController();
            tokenAbortController = controller;

            try {
                const { token } = await apiClient.get<{ token: string }>(
                    '/api/v1/log/stream-token',
                    undefined,
                    { timeoutMs: 10000, signal: controller.signal },
                );
                if (tokenAbortController === controller) {
                    tokenAbortController = null;
                }
                if (cancelled || pausedForHidden || myGen !== connectGen) return;

                const eventSource = new EventSource(`${API_BASE_URL}/api/v1/log/stream?token=${encodeURIComponent(token)}`);
                eventSourceRef.current = eventSource;

                const isCurrentSource = () =>
                    !cancelled && !pausedForHidden && myGen === connectGen && eventSourceRef.current === eventSource;

                eventSource.onopen = () => {
                    if (!isCurrentSource()) {
                        eventSource.close();
                        return;
                    }
                    retryAttempt = 0;
                    setIsConnected(true);
                    setError(null);
                    if (isReconnect) {
                        queryClient.invalidateQueries({ queryKey: ['logs', 'infinite', pageSize] });
                    }
                };

                eventSource.addEventListener('active', (event: MessageEvent<string>) => {
                    if (!isCurrentSource()) {
                        eventSource.close();
                        return;
                    }
                    try {
                        setActiveLogs(JSON.parse(event.data));
                    } catch (e) {
                        logger.error('解析进行中请求失败:', e);
                    }
                });

                eventSource.onmessage = (event) => {
                    if (!isCurrentSource()) {
                        eventSource.close();
                        return;
                    }
                    try {
                        const log: RelayLog = JSON.parse(event.data);
                        pendingLogs.push(log);
                        scheduleFlush();
                    } catch (e) {
                        logger.error('解析日志数据失败:', e);
                    }
                };

                eventSource.onerror = () => {
                    eventSource.close();
                    if (!isCurrentSource()) return;
                    eventSourceRef.current = null;
                    setIsConnected(false);
                    setActiveLogs([]);
                    setError(new Error('SSE_DISCONNECTED'));
                    scheduleReconnect(myGen);
                };
            } catch (e) {
                if (tokenAbortController === controller) {
                    tokenAbortController = null;
                }
                if (cancelled || pausedForHidden || myGen !== connectGen) return;
                setError(e instanceof Error ? e : new Error('SSE_TOKEN_FAILED'));
                logger.error('获取 stream token 失败:', e);
                scheduleReconnect(myGen);
            }
        };

        const handleVisibilityChange = () => {
            if (cancelled || typeof document === 'undefined') return;
            if (document.hidden) {
                pausedForHidden = true;
                connectGen += 1;
                abortPendingTokenRequest();
                clearTimers();
                pendingLogs.length = 0;
                closeActiveEventSource();
                setIsConnected(false);
                setActiveLogs([]);
                return;
            }
            if (pausedForHidden) {
                pausedForHidden = false;
                retryAttempt = 0;
                connect(true);
            }
        };

        if (typeof document !== 'undefined') {
            document.addEventListener('visibilitychange', handleVisibilityChange);
        }

        if (!pausedForHidden) {
            connect(false);
        }

        return () => {
            cancelled = true;
            connectGen += 1;
            if (typeof document !== 'undefined') {
                document.removeEventListener('visibilitychange', handleVisibilityChange);
            }
            abortPendingTokenRequest();
            clearTimers();
            pendingLogs.length = 0;
            closeActiveEventSource();
            setIsConnected(false);
            setActiveLogs([]);
            setError(null);
        };
    }, [liveScope, pageSize, queryClient, streamEnabled]);

    const refetch = useCallback(async () => {
        setLiveState({ scope: liveScope, items: [] });
        return logsQuery.refetch();
    }, [liveScope, logsQuery]);

    const clear = useCallback(() => {
        setLiveState({ scope: liveScope, items: [] });
        queryClient.removeQueries({ queryKey: logsInfiniteQueryKey(pageSize, filters) });
    }, [liveScope, pageSize, filters, queryClient]);

    return {
        logs,
        activeLogs: streamEnabled ? activeLogs : [],
        isConnected: streamEnabled && isConnected,
        error: streamEnabled ? error : null,
        queryError: logsQuery.error,
        hasMore: !!logsQuery.hasNextPage,
        isLoading: logsQuery.isLoading,
        isLoadingMore: logsQuery.isFetchingNextPage,
        isFetchNextPageError: logsQuery.isFetchNextPageError,
        refetch,
        isRefetching: logsQuery.isRefetching,
        loadMore,
        clear,
        warning: logsQuery.data?.pages?.[0]?.warning ?? null,
        searchMode: logsQuery.data?.pages?.[0]?.search_mode ?? null,
    };
}
