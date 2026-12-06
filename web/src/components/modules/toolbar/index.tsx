'use client';

import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
    ArrowDownWideNarrow,
    ArrowDownZA,
    ArrowUpAZ,
    ArrowUpNarrowWide,
    Clock3,
    LayoutGrid,
    List,
    Loader2,
    Network,
    Plus,
    RefreshCw,
    Search,
    SlidersHorizontal,
    WandSparkles,
    X,
} from 'lucide-react';
import { motion, AnimatePresence } from 'motion/react';
import {
    MorphingDialog,
    MorphingDialogTrigger,
    MorphingDialogContainer,
    MorphingDialogContent,
} from '@/components/ui/morphing-dialog';
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover';
import { buttonVariants } from '@/components/ui/button';
import { EASING } from '@/lib/animations/fluid-transitions';
import { cn } from '@/lib/utils';
import { useNavStore, type NavItem } from '@/components/modules/navbar';
import { useSiteUIStore } from '@/components/modules/site/ui-store';
import { useLogUIStore } from '@/components/modules/log/ui-store';
import { useProxyPoolDialogStore } from '@/components/modules/proxy-pool/dialog-store';
import { useTranslations } from 'next-intl';
import { useIsMobile } from '@/hooks/use-mobile';
import { useSearchStore } from './search-store';
import { ToolbarMenu, type ToolbarAction } from './ToolbarMenu';
import {
    useToolbarViewOptionsStore,
    TOOLBAR_PAGES,
    type ToolbarPage,
    type ToolbarSortField,
    type ToolbarSortOrder,
} from './view-options-store';

const ChannelCreateContent = lazy(() =>
    import('@/components/modules/channel/Create').then((m) => ({ default: m.CreateDialogContent }))
);
const GroupCreateContent = lazy(() =>
    import('@/components/modules/group/Create').then((m) => ({ default: m.CreateDialogContent }))
);
const GroupAutoGroupDialogContent = lazy(() =>
    import('@/components/modules/group/AutoGroupDialog').then((m) => ({ default: m.GroupAutoGroupDialogContent }))
);
const ModelCreateContent = lazy(() =>
    import('@/components/modules/model/Create').then((m) => ({ default: m.CreateDialogContent }))
);
const LogFilterPopover = lazy(() =>
    import('@/components/modules/log/FilterPopover').then((m) => ({ default: m.LogFilterPopover }))
);

function DialogLazyFallback() {
    return (
        <div className="flex items-center justify-center py-12">
            <Loader2 className="size-5 animate-spin text-muted-foreground" />
        </div>
    );
}

type CombinedSortOption = {
    value: `${ToolbarSortField}-${ToolbarSortOrder}`;
    field: ToolbarSortField;
    order: ToolbarSortOrder;
    labelKey: string;
};

const COMBINED_SORT_OPTIONS: readonly CombinedSortOption[] = [
    { value: 'name-asc', field: 'name', order: 'asc', labelKey: 'popover.nameAsc' },
    { value: 'name-desc', field: 'name', order: 'desc', labelKey: 'popover.nameDesc' },
    { value: 'created-asc', field: 'created', order: 'asc', labelKey: 'popover.createdAsc' },
    { value: 'created-desc', field: 'created', order: 'desc', labelKey: 'popover.createdDesc' },
] as const;

const SITE_SORT_OPTIONS: readonly CombinedSortOption[] = [
    { value: 'name-asc', field: 'name', order: 'asc', labelKey: 'popover.nameAsc' },
    { value: 'name-desc', field: 'name', order: 'desc', labelKey: 'popover.nameDesc' },
    { value: 'balance-desc', field: 'balance', order: 'desc', labelKey: 'popover.balanceDesc' },
    { value: 'balance-asc', field: 'balance', order: 'asc', labelKey: 'popover.balanceAsc' },
] as const;

function isToolbarPage(item: NavItem): item is ToolbarPage {
    return (TOOLBAR_PAGES as readonly NavItem[]).includes(item);
}

function CreateDialogContent({ activeItem }: { activeItem: ToolbarPage }) {
    switch (activeItem) {
        case 'site':
            return null;
        case 'channel':
            return <ChannelCreateContent />;
        case 'group':
            return <GroupCreateContent />;
        case 'model':
            return <ModelCreateContent />;
        case 'log':
            return null;
    }
}

export function Toolbar() {
    const t = useTranslations('toolbar');
    const tProxyPool = useTranslations('proxyPool');
    const isMobile = useIsMobile();
    const activeItem = useNavStore((state) => state.activeItem);
    const toolbarItem = isToolbarPage(activeItem) ? activeItem : null;
    const searchTerm = useSearchStore((s) => (toolbarItem ? s.searchTerms[toolbarItem] || '' : ''));
    const setSearchTerm = useSearchStore((s) => s.setSearchTerm);
    const layout = useToolbarViewOptionsStore((s) => (toolbarItem ? s.getLayout(toolbarItem) : 'grid'));
    const sortField = useToolbarViewOptionsStore((s) =>
        toolbarItem === 'site' || toolbarItem === 'channel' || toolbarItem === 'group' ? s.getSortField(toolbarItem) : 'name'
    );
    const sortOrder = useToolbarViewOptionsStore((s) => (toolbarItem ? s.getSortOrder(toolbarItem) : 'asc'));
    const setLayout = useToolbarViewOptionsStore((s) => s.setLayout);
    const setSortConfig = useToolbarViewOptionsStore((s) => s.setSortConfig);
    const setSortOrder = useToolbarViewOptionsStore((s) => s.setSortOrder);

    // Site actions
    const requestOpenCreateSite = useSiteUIStore((s) => s.requestOpenCreateDialog);
    const requestOpenImportDialog = useSiteUIStore((s) => s.requestOpenImportDialog);
    const requestOpenArchivedDialog = useSiteUIStore((s) => s.requestOpenArchivedDialog);
    const requestSyncAll = useSiteUIStore((s) => s.requestSyncAll);
    const requestCheckinAll = useSiteUIStore((s) => s.requestCheckinAll);

    // Log actions
    const requestLogRefresh = useLogUIStore((s) => s.requestRefresh);
    const isLogRefreshing = useLogUIStore((s) => s.isRefreshing);

    // Proxy pool
    const openProxyPool = useProxyPoolDialogStore((s) => s.open);

    const [prevActiveItem, setPrevActiveItem] = useState<NavItem>(activeItem);
    const [expandedSearchItem, setExpandedSearchItem] = useState<ToolbarPage | null>(null);
    const [viewOptionsOpen, setViewOptionsOpen] = useState(false);
    const [createDialogOpen, setCreateDialogOpen] = useState(false);
    const [createDialogPageSnapshot, setCreateDialogPageSnapshot] = useState<'channel' | 'group' | 'model' | null>(null);
    const [autoGroupDialogOpen, setAutoGroupDialogOpen] = useState(false);
    const searchTriggerRef = useRef<HTMLButtonElement | null>(null);
    const restoreSearchFocusPageRef = useRef<ToolbarPage | null>(null);

    if (prevActiveItem !== activeItem) {
        setPrevActiveItem(activeItem);
        if (createDialogOpen) setCreateDialogOpen(false);
        if (autoGroupDialogOpen) setAutoGroupDialogOpen(false);
        if (expandedSearchItem !== null) setExpandedSearchItem(null);
        if (viewOptionsOpen) setViewOptionsOpen(false);
    }

    const searchExpanded = expandedSearchItem === toolbarItem;

    useEffect(() => {
        if (!searchExpanded && !isMobile && restoreSearchFocusPageRef.current !== null) {
            const targetPage = restoreSearchFocusPageRef.current;
            restoreSearchFocusPageRef.current = null;
            if (targetPage !== toolbarItem) return;
            const raf = window.requestAnimationFrame(() => {
                searchTriggerRef.current?.focus();
            });
            return () => window.cancelAnimationFrame(raf);
        }
    }, [searchExpanded, isMobile, toolbarItem]);

    const closeSearchAndRestoreFocus = useCallback((page: ToolbarPage) => {
        restoreSearchFocusPageRef.current = page;
        setSearchTerm(page, '');
        setExpandedSearchItem(null);
    }, [setSearchTerm]);

    const handleSearchExitComplete = useCallback(() => {
        const targetPage = restoreSearchFocusPageRef.current;
        restoreSearchFocusPageRef.current = null;
        if (!targetPage || targetPage !== toolbarItem) return;
        searchTriggerRef.current?.focus();
    }, [toolbarItem]);

    const openCreateDialog = useCallback((page: 'channel' | 'group' | 'model') => {
        setCreateDialogPageSnapshot(page);
        setCreateDialogOpen(true);
    }, []);
    const handleCreateDialogExitComplete = useCallback(() => {
        setCreateDialogPageSnapshot(null);
    }, []);

    const isLogToolbar = toolbarItem === 'log';
    const showLayoutOptions = toolbarItem === 'channel' || toolbarItem === 'model';
    const showSiteSortOptions = toolbarItem === 'site';
    const showCombinedSortOptions = toolbarItem === 'channel' || toolbarItem === 'group';
    const showSortOptions = !isLogToolbar;

    // 构建工具栏按钮配置
    const actions = useMemo((): ToolbarAction[] => {
        const result: ToolbarAction[] = [];

        if (toolbarItem === 'site') {
            result.push(
                {
                    id: 'proxy-pool',
                    icon: <Network className="size-4" />,
                    label: tProxyPool('name'),
                    onClick: () => openProxyPool(),
                    priority: 'large',
                },
                {
                    id: 'create-site',
                    icon: <Plus className="size-4" />,
                    label: t('actions.createSite'),
                    onClick: requestOpenCreateSite,
                    priority: 'desktop',
                }
            );
        }

        if (toolbarItem === 'channel') {
            result.push({
                id: 'create-channel',
                icon: <Plus className="size-4" />,
                label: t('actions.createChannel'),
                onClick: () => openCreateDialog('channel'),
                priority: 'desktop',
            });
        }

        if (toolbarItem === 'group') {
            result.push(
                {
                    id: 'auto-group',
                    icon: <WandSparkles className="size-4" />,
                    label: t('actions.autoGroup'),
                    onClick: () => setAutoGroupDialogOpen(true),
                    priority: 'large',
                },
                {
                    id: 'create-group',
                    icon: <Plus className="size-4" />,
                    label: t('actions.createGroup'),
                    onClick: () => openCreateDialog('group'),
                    priority: 'desktop',
                }
            );
        }

        if (toolbarItem === 'model') {
            result.push({
                id: 'create-model',
                icon: <Plus className="size-4" />,
                label: t('actions.createModel'),
                onClick: () => openCreateDialog('model'),
                priority: 'desktop',
            });
        }

        if (toolbarItem === 'log') {
            result.push({
                id: 'refresh',
                icon: <RefreshCw className={cn('size-4', isLogRefreshing && 'animate-spin')} />,
                label: t('actions.refresh'),
                onClick: requestLogRefresh,
                disabled: isLogRefreshing,
                priority: 'desktop',
            });
        }

        return result;
    }, [
        toolbarItem,
        isLogRefreshing,
        openProxyPool,
        requestOpenCreateSite,
        requestLogRefresh,
        openCreateDialog,
        t,
        tProxyPool,
    ]);

    const runSiteGlobalAction = (action: () => void) => {
        setViewOptionsOpen(false);
        action();
    };

    return (
        <>
            {toolbarItem ? (
            <AnimatePresence mode={isMobile ? 'sync' : 'wait'} initial={false}>
                <motion.div
                    key="toolbar"
                    initial={{ opacity: 0, scale: 0.94 }}
                    animate={{ opacity: 1, scale: 1 }}
                    exit={isMobile ? undefined : { opacity: 0, scale: 0.94 }}
                    transition={{ duration: 0.18, ease: EASING.easeOutExpo }}
                    className="flex items-center gap-1 md:gap-2"
                >
                    {/* 搜索框 - 移动端展开时覆盖整条顶栏第一行，桌面端右对齐展开 */}
                    <div className="h-9 w-9 md:relative">
                        {!searchExpanded ? (
                            <motion.button
                                ref={searchTriggerRef}
                                type="button"
                                layoutId={isMobile ? undefined : 'search-box'}
                                aria-label={t('search')}
                                title={t('search')}
                                onClick={() => setExpandedSearchItem(toolbarItem)}
                                className={buttonVariants({
                                    variant: 'ghost',
                                    size: 'icon',
                                    className:
                                        'relative h-9 w-9 rounded-xl transition-[color,transform] duration-150 hover:bg-transparent text-muted-foreground hover:text-foreground active:scale-95',
                                })}
                            >
                                <motion.span layout={isMobile ? false : 'position'}>
                                    <Search className="size-4 transition-colors duration-200" />
                                </motion.span>
                                {searchTerm.trim().length > 0 && (
                                    <span className="pointer-events-none absolute top-1.5 right-1.5 size-1.5 rounded-full bg-primary" />
                                )}
                            </motion.button>
                        ) : null}
                        <AnimatePresence onExitComplete={handleSearchExitComplete}>
                            {searchExpanded ? (
                                <motion.div
                                    key="search-expanded"
                                    layoutId={isMobile ? undefined : 'search-box'}
                                    initial={isMobile ? { opacity: 0, scaleX: 0.88, y: -4 } : undefined}
                                    animate={isMobile ? { opacity: 1, scaleX: 1, y: 0 } : undefined}
                                    exit={isMobile ? { opacity: 0, scaleX: 0.92, y: -3 } : undefined}
                                    className="absolute inset-x-0 top-[calc(0.5rem+env(safe-area-inset-top))] z-30 flex h-11 origin-right items-center gap-2 rounded-xl border border-border bg-background/95 px-3 shadow-md backdrop-blur-md md:inset-x-auto md:right-0 md:top-0 md:h-9 md:shadow-sm"
                                    transition={
                                        isMobile
                                            ? { duration: 0.2, ease: EASING.easeOutExpo }
                                            : { type: 'spring', stiffness: 400, damping: 30 }
                                    }
                                >
                                    <motion.span layout={isMobile ? false : 'position'}>
                                        <Search className="size-4 text-muted-foreground shrink-0" />
                                    </motion.span>
                                    <input
                                        type="text"
                                        aria-label={t('search')}
                                        placeholder={t('searchPlaceholder')}
                                        value={searchTerm}
                                        onChange={(e) => setSearchTerm(toolbarItem, e.target.value)}
                                        onKeyDown={(e) => {
                                            if (e.key === 'Escape') {
                                                closeSearchAndRestoreFocus(toolbarItem);
                                            }
                                        }}
                                        autoFocus
                                        className="min-w-0 flex-1 bg-transparent text-base md:w-48 md:flex-none md:text-sm outline-none placeholder:text-muted-foreground"
                                    />
                                    <button
                                        type="button"
                                        aria-label={t('clearSearch')}
                                        onClick={() => closeSearchAndRestoreFocus(toolbarItem)}
                                        className="p-1 md:p-0.5 rounded shrink-0 text-muted-foreground hover:text-foreground transition-[color,transform] duration-150 active:scale-90"
                                    >
                                        <X className="size-4 md:size-3.5" />
                                    </button>
                                </motion.div>
                            ) : null}
                        </AnimatePresence>
                    </div>

                    {/* 日志页面的筛选按钮（按需懒加载） */}
                    {isLogToolbar && (
                        <Suspense fallback={<div className="size-9" />}>
                            <LogFilterPopover />
                        </Suspense>
                    )}

                    {/* 视图与排序设置按钮 - 始终可见（除了日志页面） */}
                    {!isLogToolbar && (
                        <Popover open={viewOptionsOpen} onOpenChange={setViewOptionsOpen}>
                            <PopoverTrigger asChild>
                                <button
                                    type="button"
                                    aria-label={t('popover.ariaLabel')}
                                    title={t('popover.ariaLabel')}
                                    className={buttonVariants({
                                        variant: 'ghost',
                                        size: 'icon',
                                        className:
                                            'rounded-xl transition-none hover:bg-transparent text-muted-foreground hover:text-foreground',
                                    })}
                                >
                                    <SlidersHorizontal className="size-4 transition-colors duration-300" />
                                </button>
                            </PopoverTrigger>
                            <PopoverContent
                                align="end"
                                side="bottom"
                                sideOffset={8}
                                className="w-64 max-w-[calc(100vw-1rem)] rounded-2xl border border-border/60 bg-card p-3 shadow-xl"
                            >
                                <div className="grid gap-3">
                                    {showLayoutOptions && (
                                        <div className="grid gap-2">
                                            <p className="text-xs font-medium text-muted-foreground">
                                                {t('popover.layout')}
                                            </p>
                                            <div className="grid grid-cols-2 gap-2">
                                                <button
                                                    type="button"
                                                    onClick={() => setLayout(toolbarItem, 'grid')}
                                                    className={cn(
                                                        'h-8 rounded-lg border text-xs font-medium inline-flex items-center justify-center gap-1.5 transition-colors',
                                                        layout === 'grid'
                                                            ? 'border-primary/30 bg-primary text-primary-foreground'
                                                            : 'border-border bg-muted/20 text-foreground hover:bg-muted/30'
                                                    )}
                                                >
                                                    <LayoutGrid className="size-3.5" />
                                                    {t('popover.grid')}
                                                </button>
                                                <button
                                                    type="button"
                                                    onClick={() => setLayout(toolbarItem, 'list')}
                                                    className={cn(
                                                        'h-8 rounded-lg border text-xs font-medium inline-flex items-center justify-center gap-1.5 transition-colors',
                                                        layout === 'list'
                                                            ? 'border-primary/30 bg-primary text-primary-foreground'
                                                            : 'border-border bg-muted/20 text-foreground hover:bg-muted/30'
                                                    )}
                                                >
                                                    <List className="size-3.5" />
                                                    {t('popover.list')}
                                                </button>
                                            </div>
                                        </div>
                                    )}

                                    {showSortOptions && (
                                        <div className="grid gap-2">
                                            <p className="text-xs font-medium text-muted-foreground">
                                                {t('popover.sort')}
                                            </p>
                                            {showSiteSortOptions ? (
                                                <div className="grid grid-cols-2 gap-2">
                                                    {SITE_SORT_OPTIONS.map((option) => (
                                                        <button
                                                            key={option.value}
                                                            type="button"
                                                            onClick={() => {
                                                                const active =
                                                                    sortField === option.field &&
                                                                    sortOrder === option.order;
                                                                setSortConfig(
                                                                    'site',
                                                                    active ? 'default' : option.field,
                                                                    active ? 'asc' : option.order
                                                                );
                                                            }}
                                                            className={cn(
                                                                'h-8 rounded-lg border text-xs font-medium inline-flex items-center justify-center gap-1.5 transition-colors',
                                                                sortField === option.field &&
                                                                    sortOrder === option.order
                                                                    ? 'border-primary/30 bg-primary text-primary-foreground'
                                                                    : 'border-border bg-muted/20 text-foreground hover:bg-muted/30'
                                                            )}
                                                        >
                                                            {option.field === 'balance' ? (
                                                                option.order === 'desc' ? (
                                                                    <ArrowDownWideNarrow className="size-3.5" />
                                                                ) : (
                                                                    <ArrowUpNarrowWide className="size-3.5" />
                                                                )
                                                            ) : option.order === 'desc' ? (
                                                                <ArrowDownZA className="size-3.5" />
                                                            ) : (
                                                                <ArrowUpAZ className="size-3.5" />
                                                            )}
                                                            {t(option.labelKey)}
                                                        </button>
                                                    ))}
                                                </div>
                                            ) : showCombinedSortOptions ? (
                                                <div className="grid grid-cols-2 gap-2">
                                                    {COMBINED_SORT_OPTIONS.map((option) => (
                                                        <button
                                                            key={option.value}
                                                            type="button"
                                                            onClick={() => {
                                                                if (
                                                                    toolbarItem === 'channel' ||
                                                                    toolbarItem === 'group'
                                                                ) {
                                                                    setSortConfig(
                                                                        toolbarItem,
                                                                        option.field,
                                                                        option.order
                                                                    );
                                                                }
                                                            }}
                                                            className={cn(
                                                                'h-8 rounded-lg border text-xs font-medium inline-flex items-center justify-center gap-1.5 transition-colors',
                                                                sortField === option.field &&
                                                                    sortOrder === option.order
                                                                    ? 'border-primary/30 bg-primary text-primary-foreground'
                                                                    : 'border-border bg-muted/20 text-foreground hover:bg-muted/30'
                                                            )}
                                                        >
                                                            {option.field === 'name' ? (
                                                                option.order === 'desc' ? (
                                                                    <ArrowDownZA className="size-3.5" />
                                                                ) : (
                                                                    <ArrowUpAZ className="size-3.5" />
                                                                )
                                                            ) : (
                                                                <Clock3 className="size-3.5" />
                                                            )}
                                                            {t(option.labelKey)}
                                                        </button>
                                                    ))}
                                                </div>
                                            ) : (
                                                <div className="grid grid-cols-2 gap-2">
                                                    <button
                                                        type="button"
                                                        onClick={() => setSortOrder(toolbarItem, 'asc')}
                                                        className={cn(
                                                            'h-8 rounded-lg border text-xs font-medium inline-flex items-center justify-center gap-1.5 transition-colors',
                                                            sortOrder === 'asc'
                                                                ? 'border-primary/30 bg-primary text-primary-foreground'
                                                                : 'border-border bg-muted/20 text-foreground hover:bg-muted/30'
                                                        )}
                                                    >
                                                        <ArrowUpAZ className="size-3.5" />
                                                        {t('popover.nameAsc')}
                                                    </button>
                                                    <button
                                                        type="button"
                                                        onClick={() => setSortOrder(toolbarItem, 'desc')}
                                                        className={cn(
                                                            'h-8 rounded-lg border text-xs font-medium inline-flex items-center justify-center gap-1.5 transition-colors',
                                                            sortOrder === 'desc'
                                                                ? 'border-primary/30 bg-primary text-primary-foreground'
                                                                : 'border-border bg-muted/20 text-foreground hover:bg-muted/30'
                                                        )}
                                                    >
                                                        <ArrowDownZA className="size-3.5" />
                                                        {t('popover.nameDesc')}
                                                    </button>
                                                </div>
                                            )}
                                        </div>
                                    )}

                                    {/* 站点页面的全局操作（点击后自动收起 Popover） */}
                                    {toolbarItem === 'site' && (
                                        <div className="grid gap-2">
                                            <p className="text-xs font-medium text-muted-foreground">
                                                {t('siteGlobal.title')}
                                            </p>
                                            <div className="grid gap-2">
                                                <button
                                                    type="button"
                                                    onClick={() => runSiteGlobalAction(requestOpenImportDialog)}
                                                    className="h-8 rounded-lg border px-2 text-xs font-medium text-left transition-colors border-border bg-muted/20 text-foreground hover:bg-muted/30"
                                                >
                                                    {t('siteGlobal.import')}
                                                </button>
                                                <button
                                                    type="button"
                                                    onClick={() => runSiteGlobalAction(requestSyncAll)}
                                                    className="h-8 rounded-lg border px-2 text-xs font-medium text-left transition-colors border-border bg-muted/20 text-foreground hover:bg-muted/30"
                                                >
                                                    {t('siteGlobal.syncAll')}
                                                </button>
                                                <button
                                                    type="button"
                                                    onClick={() => runSiteGlobalAction(requestCheckinAll)}
                                                    className="h-8 rounded-lg border px-2 text-xs font-medium text-left transition-colors border-border bg-muted/20 text-foreground hover:bg-muted/30"
                                                >
                                                    {t('siteGlobal.checkinAll')}
                                                </button>
                                                <button
                                                    type="button"
                                                    onClick={() => runSiteGlobalAction(requestOpenArchivedDialog)}
                                                    className="h-8 rounded-lg border px-2 text-xs font-medium text-left transition-colors border-border bg-muted/20 text-foreground hover:bg-muted/30"
                                                >
                                                    {t('siteGlobal.archived')}
                                                </button>
                                            </div>
                                        </div>
                                    )}
                                </div>
                            </PopoverContent>
                        </Popover>
                    )}

                    {/* 统一的工具按钮菜单（新增 + 按钮位于最右侧） */}
                    <ToolbarMenu actions={actions} />
                </motion.div>
            </AnimatePresence>
            ) : null}

            {/* 对话框宿主常驻以避免切页打断退出动画，内部由 MorphingDialogContainer 懒挂载并在退场后卸载 */}
            <div className="hidden">
                <MorphingDialog
                    open={createDialogOpen}
                    onOpenChange={setCreateDialogOpen}
                    onExitComplete={handleCreateDialogExitComplete}
                >
                    <MorphingDialogTrigger>
                        <button type="button" className="hidden">
                            Hidden trigger
                        </button>
                    </MorphingDialogTrigger>
                    <MorphingDialogContainer>
                        <MorphingDialogContent
                            className={cn(
                                'relative w-[calc(100vw-1rem)] sm:w-screen max-w-full bg-card text-card-foreground px-4 py-3 sm:px-6 sm:py-4 rounded-2xl sm:rounded-3xl flex flex-col',
                                createDialogPageSnapshot === 'group'
                                    ? 'h-auto max-h-[calc(100dvh-1rem)] overflow-y-auto overscroll-contain md:h-[calc(100vh-2rem)] md:max-h-none md:max-w-4xl md:overflow-hidden'
                                    : createDialogPageSnapshot === 'channel'
                                      ? 'h-auto max-h-[calc(100dvh-1rem)] overflow-y-auto overscroll-contain md:max-w-2xl'
                                      : 'h-[calc(100dvh-1rem)] overflow-hidden sm:h-[calc(100vh-2rem)] md:max-w-4xl',
                            )}
                        >
                            {createDialogPageSnapshot && (
                                <Suspense fallback={<DialogLazyFallback />}>
                                    <CreateDialogContent activeItem={createDialogPageSnapshot} />
                                </Suspense>
                            )}
                        </MorphingDialogContent>
                    </MorphingDialogContainer>
                </MorphingDialog>

                <MorphingDialog open={autoGroupDialogOpen} onOpenChange={setAutoGroupDialogOpen}>
                    <MorphingDialogTrigger>
                        <button type="button" className="hidden">
                            Hidden trigger
                        </button>
                    </MorphingDialogTrigger>
                    <MorphingDialogContainer>
                        <MorphingDialogContent className="w-[calc(100vw-1rem)] sm:w-fit max-w-full bg-card text-card-foreground px-4 py-3 sm:px-6 sm:py-4 rounded-2xl sm:rounded-3xl shadow-sm max-h-[calc(100dvh-1rem)] flex flex-col overflow-hidden">
                            <Suspense fallback={<DialogLazyFallback />}>
                                <GroupAutoGroupDialogContent />
                            </Suspense>
                        </MorphingDialogContent>
                    </MorphingDialogContainer>
                </MorphingDialog>
            </div>
        </>
    );
}

export { useSearchStore } from './search-store';
export { useToolbarViewOptionsStore } from './view-options-store';
