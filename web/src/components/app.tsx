'use client';

import { lazy, Suspense, useEffect, useRef } from 'react';
import { motion, AnimatePresence } from 'motion/react';
import { useAuth } from '@/api/endpoints/user';
import { ContentLoader } from '@/route/content-loader';
import { NavBar, useNavStore, syncNavWithHash } from '@/components/modules/navbar';
import { useTranslations } from 'next-intl';
import Logo from '@/components/modules/logo';
import { Toolbar } from '@/components/modules/toolbar';
import { ChannelTabSwitcher } from '@/components/modules/channel/TabSwitcher';
import { ProxyPoolDialogHost } from '@/components/modules/proxy-pool/ProxyPoolDialogHost';
import { EASING, ENTRANCE_VARIANTS, MOBILE_PAGE_TRANSITION } from '@/lib/animations/fluid-transitions';
import { useQueryClient } from '@tanstack/react-query';
import { CONTENT_MAP } from '@/route';
import { apiClient } from '@/api/client';
import { logger } from '@/lib/logger';
import { useHomeViewStore } from '@/components/modules/home/store';
import { useChannelTabStore } from '@/components/modules/channel/tab-store';
import { useIsMobile } from '@/hooks/use-mobile';

const LoginForm = lazy(() =>
    import('@/components/modules/login').then((m) => ({ default: m.LoginForm }))
);
const APIKeyDashboard = lazy(() =>
    import('@/components/modules/apikey-dashboard').then((m) => ({ default: m.APIKeyDashboard }))
);

function FullscreenFallback() {
    return (
        <div className="min-h-dvh flex items-center justify-center bg-background">
            <Logo size={96} animate />
        </div>
    );
}

export function AppContainer() {
    const { isAuthenticated, isAPIKeyAuth, isLoading: authLoading } = useAuth();
    const activeItem = useNavStore((state) => state.activeItem);
    const direction = useNavStore((state) => state.direction);
    const isMobile = useIsMobile();
    const t = useTranslations('navbar');
    const queryClient = useQueryClient();
    const bootstrapStartedRef = useRef(false);

    // 同步 URL hash 导航（支持刷新保持、链接直达、浏览器前进/后退）
    useEffect(() => {
        return syncNavWithHash();
    }, []);

    // 首屏最早的 server-rendered loader：一旦客户端开始渲染，就淡出移除
    useEffect(() => {
        const el = document.getElementById('initial-loader');
        if (!el) return;

        el.classList.add('octo-hide');
        const timer = setTimeout(() => el.remove(), 220);
        return () => clearTimeout(timer);
    }, []);

    // 后台预取数据 — 不阻塞内容渲染，React Query 缓存就绪后自动触发组件重渲染
    useEffect(() => {
        if (!isAuthenticated) {
            bootstrapStartedRef.current = false;
            return;
        }
        if (authLoading) return;
        if (bootstrapStartedRef.current) return;
        bootstrapStartedRef.current = true;

        const prefetches: Array<Promise<unknown>> = [];

        if (isAPIKeyAuth) {
            prefetches.push(
                queryClient.prefetchQuery({
                    queryKey: ['apikey', 'dashboard', 'stats'],
                    queryFn: ({ signal }) => apiClient.get('/api/v1/apikey/stats', undefined, { signal }),
                })
            );
        } else {
            const currentItem = useNavStore.getState().activeItem;
            const component = CONTENT_MAP[currentItem];
            if (component?.preload) {
                prefetches.push(component.preload());
            }

            switch (currentItem) {
                case 'home': {
                    const period = useHomeViewStore.getState().chartPeriod;
                    // Activity 始终需要 daily，Rank 始终需要 channels/list
                    prefetches.push(
                        queryClient.prefetchQuery({
                            queryKey: ['stats', 'daily'],
                            queryFn: ({ signal }) => apiClient.get('/api/v1/stats/daily', undefined, { signal }),
                        })
                    );
                    prefetches.push(
                        queryClient.prefetchQuery({
                            queryKey: ['channels', 'list'],
                            queryFn: ({ signal }) => apiClient.get('/api/v1/channel/list', undefined, { signal }),
                        })
                    );
                    if (period === '1') {
                        prefetches.push(
                            queryClient.prefetchQuery({
                                queryKey: ['stats', 'hourly'],
                                queryFn: ({ signal }) => apiClient.get('/api/v1/stats/hourly', undefined, { signal }),
                            })
                        );
                    } else if (period === 'all') {
                        prefetches.push(
                            queryClient.prefetchQuery({
                                queryKey: ['stats', 'total'],
                                queryFn: ({ signal }) => apiClient.get('/api/v1/stats/total', undefined, { signal }),
                            })
                        );
                    }
                    break;
                }
                case 'site': {
                    prefetches.push(
                        queryClient.prefetchQuery({
                            queryKey: ['sites', 'list'],
                            queryFn: ({ signal }) => apiClient.get('/api/v1/site/list', undefined, { signal }),
                        })
                    );
                    break;
                }
                case 'channel': {
                    const activeTab = useChannelTabStore.getState().activeTab;
                    if (activeTab === 'site') {
                        prefetches.push(
                            queryClient.prefetchQuery({
                                queryKey: ['site-channel', 'list', { includeHistory: true }],
                                queryFn: ({ signal }) => apiClient.get('/api/v1/site-channel/list?include_history=true', undefined, { signal }),
                            })
                        );
                    } else {
                        prefetches.push(
                            queryClient.prefetchQuery({
                                queryKey: ['channels', 'list'],
                                queryFn: ({ signal }) => apiClient.get('/api/v1/channel/list', undefined, { signal }),
                            })
                        );
                    }
                    break;
                }
                case 'group': {
                    prefetches.push(
                        queryClient.prefetchQuery({
                            queryKey: ['groups', 'list'],
                            queryFn: ({ signal }) => apiClient.get('/api/v1/group/list', undefined, { signal }),
                        })
                    );
                    prefetches.push(
                        queryClient.prefetchQuery({
                            queryKey: ['models', 'channel'],
                            queryFn: ({ signal }) => apiClient.get('/api/v1/model/channel', undefined, { signal }),
                        })
                    );
                    break;
                }
                case 'model': {
                    prefetches.push(
                        queryClient.prefetchQuery({
                            queryKey: ['models', 'list'],
                            queryFn: ({ signal }) => apiClient.get('/api/v1/model/list', undefined, { signal }),
                        })
                    );
                    break;
                }
                case 'setting': {
                    prefetches.push(
                        queryClient.prefetchQuery({
                            queryKey: ['apikeys', 'list'],
                            queryFn: ({ signal }) => apiClient.get('/api/v1/apikey/list', undefined, { signal }),
                        })
                    );
                    break;
                }
                default:
                    break;
            }
        }

        Promise.allSettled(prefetches).catch((e) => {
            logger.warn('bootstrap prefetch failed:', e);
        });
    }, [authLoading, isAuthenticated, isAPIKeyAuth, queryClient]);

    // 仅以认证检查作为门控，取消人为 Logo 动画延迟阻塞
    if (authLoading) {
        return <FullscreenFallback />;
    }

    // API Key 认证模式 - 显示 API Key Dashboard
    if (isAPIKeyAuth) {
        return (
            <Suspense fallback={<FullscreenFallback />}>
                <AnimatePresence mode="wait">
                    <APIKeyDashboard key="apikey-dashboard" />
                </AnimatePresence>
            </Suspense>
        );
    }

    // 登录页面
    if (!isAuthenticated) {
        return (
            <Suspense fallback={<FullscreenFallback />}>
                <AnimatePresence mode="wait">
                    <LoginForm key="login" />
                </AnimatePresence>
            </Suspense>
        );
    }

    // 主界面
    return (
        <motion.div
            key="main-app"
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            transition={{ duration: 0.2, ease: EASING.easeOutCubic }}
            className="mx-auto flex h-dvh max-w-6xl flex-col overflow-hidden pl-[max(0.75rem,env(safe-area-inset-left))] pr-[max(0.75rem,env(safe-area-inset-right))] md:grid md:grid-cols-[auto_1fr] md:gap-6 md:pl-6 md:pr-6"
        >
            <NavBar />
            <main className="flex min-h-0 w-full min-w-0 flex-1 flex-col">
                <header className="relative grid flex-none grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-2 gap-y-2 pt-[calc(0.5rem+env(safe-area-inset-top))] pb-2 md:my-6 md:grid-cols-[auto_auto_minmax(0,1fr)_auto] md:items-center md:gap-y-0 md:pt-0 md:pb-0 md:px-2">
                    <div className="col-start-1 row-start-1 shrink-0 transition-transform duration-150 hover:scale-105 active:scale-95">
                        <Logo size={34} className="md:size-12" />
                    </div>
                    <div className="col-start-2 row-start-1 min-w-0 overflow-hidden">
                        <AnimatePresence mode={isMobile ? 'popLayout' : 'wait'} initial={false} custom={direction}>
                            <motion.div
                                key={activeItem}
                                custom={direction}
                                variants={{
                                    initial: (dir: number) => ({
                                        y: isMobile ? 10 * dir : 20 * dir,
                                        opacity: 0,
                                    }),
                                    animate: {
                                        y: 0,
                                        opacity: 1,
                                    },
                                    exit: (dir: number) => ({
                                        y: isMobile ? -10 * dir : -20 * dir,
                                        opacity: 0,
                                    }),
                                }}
                                initial="initial"
                                animate="animate"
                                exit="exit"
                                transition={{ duration: isMobile ? 0.18 : 0.2, ease: EASING.easeOutExpo }}
                                className="flex min-w-0 items-baseline"
                            >
                                <h1 className="truncate text-lg font-bold tracking-tight sm:text-2xl md:mt-1 md:text-3xl">
                                    {t(activeItem)}
                                </h1>
                            </motion.div>
                        </AnimatePresence>
                    </div>
                    {activeItem === 'channel' && (
                        <motion.div
                            initial={{ opacity: 0, y: -4 }}
                            animate={{ opacity: 1, y: 0 }}
                            transition={{ duration: 0.2, ease: EASING.easeOutExpo }}
                            className="col-span-3 row-start-2 min-w-0 md:col-span-1 md:col-start-3 md:row-start-1 md:self-center md:pl-4"
                        >
                            <ChannelTabSwitcher />
                        </motion.div>
                    )}
                    <div className="col-start-3 row-start-1 justify-self-end flex min-h-11 items-center gap-1 md:relative md:col-start-4 md:min-h-[36px] md:gap-3">
                        <Toolbar />
                    </div>
                </header>
                <AnimatePresence mode={isMobile ? 'sync' : 'wait'} initial={false}>
                    <motion.div
                        key={activeItem}
                        variants={isMobile ? undefined : ENTRANCE_VARIANTS.content}
                        initial={isMobile ? { opacity: 0, x: 16 * direction } : 'initial'}
                        animate={isMobile ? { opacity: 1, x: 0 } : 'animate'}
                        exit={isMobile ? undefined : { opacity: 0, scale: 0.98 }}
                        transition={isMobile ? MOBILE_PAGE_TRANSITION : { duration: 0.2, ease: EASING.easeOutExpo }}
                        className="h-full min-h-0 flex-1"
                    >
                        <ContentLoader activeRoute={activeItem} />
                    </motion.div>
                </AnimatePresence>
                <ProxyPoolDialogHost />
            </main>
        </motion.div>
    );
}
