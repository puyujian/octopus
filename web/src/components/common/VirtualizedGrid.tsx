'use client';

import {
    memo,
    type ReactNode,
    type Ref,
    useCallback,
    useEffect,
    useImperativeHandle,
    useMemo,
    useRef,
    useState,
} from 'react';
import { useVirtualizer } from '@tanstack/react-virtual';

const BREAKPOINTS = {
    sm: 640,
    md: 768,
    lg: 960,
    xl: 1280,
    '2xl': 1536,
} as const;

type Breakpoint = keyof typeof BREAKPOINTS;
type ResponsiveColumns = Partial<Record<Breakpoint | 'default', number>>;

export interface VirtualizedGridHandle {
    scrollToIndex: (
        itemIndex: number,
        options?: { align?: 'start' | 'center' | 'end' | 'auto'; behavior?: 'auto' | 'smooth' }
    ) => void;
    scrollToTop: () => void;
}

interface VirtualizedGridProps<T> {
    gridRef?: Ref<VirtualizedGridHandle>;
    items: T[];
    layout?: 'grid' | 'list';
    columns: ResponsiveColumns | ((containerWidth: number) => number);
    estimateItemHeight: number;
    gap?: number;
    overscan?: number;
    getItemKey: (item: T, index: number) => string | number;
    renderItem: (item: T, index: number) => ReactNode;
    header?: ReactNode;
    footer?: ReactNode;
    onReachEnd?: () => void;
    reachEndEnabled?: boolean;
    reachEndOffset?: number;
    onScroll?: (info: { scrollTop: number; scrollHeight: number; clientHeight: number }) => void;
}

function getColumnsForWidth(
    width: number,
    columns: ResponsiveColumns,
): number {
    if (width >= BREAKPOINTS['2xl'] && columns['2xl'] !== undefined) return columns['2xl'];
    if (width >= BREAKPOINTS.xl && columns.xl !== undefined) return columns.xl;
    if (width >= BREAKPOINTS.lg && columns.lg !== undefined) return columns.lg;
    if (width >= BREAKPOINTS.md && columns.md !== undefined) return columns.md;
    if (width >= BREAKPOINTS.sm && columns.sm !== undefined) return columns.sm;
    return columns.default ?? 1;
}

interface VirtualizedRowContentProps<T> {
    items: T[];
    rowStartIndex: number;
    rowEndIndex: number;
    columnCount: number;
    gap: number;
    rowPaddingBottom: number;
    getItemKey: (item: T, index: number) => string | number;
    renderItem: (item: T, index: number) => ReactNode;
}

function VirtualizedRowContentInner<T>({
    items,
    rowStartIndex,
    rowEndIndex,
    columnCount,
    gap,
    rowPaddingBottom,
    getItemKey,
    renderItem,
}: VirtualizedRowContentProps<T>) {
    const rowItems = items.slice(rowStartIndex, rowEndIndex);

    return (
        <div
            className="grid"
            style={{
                gridTemplateColumns: `repeat(${columnCount}, minmax(0, 1fr))`,
                gap: `${gap}px`,
                paddingBottom: `${rowPaddingBottom}px`,
            }}
        >
            {rowItems.map((item, columnIndex) => {
                const itemIndex = rowStartIndex + columnIndex;
                return (
                    <div key={String(getItemKey(item, itemIndex))} className="min-w-0">
                        {renderItem(item, itemIndex)}
                    </div>
                );
            })}
        </div>
    );
}

// 行级 memo：滚动期间虚拟列表更新可视区间或位移时，避免已挂载的可见卡片全部重渲染
const VirtualizedRowContent = memo(VirtualizedRowContentInner) as <T>(
    props: VirtualizedRowContentProps<T>
) => ReactNode;

export function VirtualizedGrid<T>({
    gridRef,
    items,
    layout = 'grid',
    columns,
    estimateItemHeight,
    gap = 16,
    overscan = 4,
    getItemKey,
    renderItem,
    header = null,
    footer = null,
    onReachEnd,
    reachEndEnabled = false,
    reachEndOffset = 1,
    onScroll,
}: VirtualizedGridProps<T>) {
    'use no memo';

    // 保持 SSR 与客户端首帧初始值一致，避免移动端 hydration mismatch；挂载后由 ResizeObserver 立即更新为真实宽度
    const [containerWidth, setContainerWidth] = useState(1024);
    const containerRef = useRef<HTMLDivElement | null>(null);
    const reachEndTriggeredRowCountRef = useRef<number | null>(null);

    useEffect(() => {
        const el = containerRef.current;
        if (!el) return;

        const updateWidth = () => {
            const nextWidth = el.clientWidth;
            setContainerWidth((prev) => (prev === nextWidth ? prev : nextWidth));
        };

        updateWidth();

        if (typeof ResizeObserver === 'undefined') return;
        const observer = new ResizeObserver(updateWidth);
        observer.observe(el);

        return () => {
            observer.disconnect();
        };
    }, []);

    const columnCount = useMemo(() => {
        if (layout === 'list') return 1;
        if (typeof columns === 'function') {
            return Math.max(1, columns(containerWidth));
        }
        return Math.max(1, getColumnsForWidth(containerWidth, columns));
    }, [layout, containerWidth, columns]);

    const itemRowCount = useMemo(
        () => (items.length === 0 ? 0 : Math.ceil(items.length / columnCount)),
        [items.length, columnCount]
    );
    const hasHeaderRow = header !== null;
    const headerRowCount = hasHeaderRow ? 1 : 0;
    const hasFooterRow = footer !== null;
    const rowCount = headerRowCount + itemRowCount + (hasFooterRow ? 1 : 0);

    const getVirtualRowKey = useCallback((rowIndex: number) => {
        if (hasHeaderRow && rowIndex === 0) {
            return '__virtual-header__';
        }

        const itemRowIndex = rowIndex - headerRowCount;

        if (hasFooterRow && itemRowIndex === itemRowCount) {
            return '__virtual-footer__';
        }

        const rowStartIndex = itemRowIndex * columnCount;
        const firstItem = items[rowStartIndex];
        if (!firstItem) return `row-${layout}-${columnCount}-empty-${rowIndex}`;

        return `row-${layout}-${columnCount}-${String(getItemKey(firstItem, rowStartIndex))}`;
    }, [hasHeaderRow, headerRowCount, hasFooterRow, itemRowCount, layout, columnCount, items, getItemKey]);

    // eslint-disable-next-line react-hooks/incompatible-library
    const rowVirtualizer = useVirtualizer({
        count: rowCount,
        getScrollElement: () => containerRef.current,
        getItemKey: getVirtualRowKey,
        estimateSize: () => estimateItemHeight + gap,
        measureElement: (element) =>
            element instanceof HTMLElement
                ? element.offsetHeight
                : element.getBoundingClientRect().height,
        overscan,
    });

    useEffect(() => {
        rowVirtualizer.measure();
    }, [layout, columnCount, gap, estimateItemHeight, rowVirtualizer]);

    useImperativeHandle(gridRef, () => ({
        scrollToIndex: (itemIndex, options) => {
            if (itemIndex < 0 || itemIndex >= items.length) return;
            const targetRowIndex = headerRowCount + Math.floor(itemIndex / columnCount);
            rowVirtualizer.scrollToIndex(targetRowIndex, {
                align: options?.align ?? 'center',
                behavior: options?.behavior ?? 'smooth',
            });
        },
        scrollToTop: () => {
            containerRef.current?.scrollTo({ top: 0, behavior: 'auto' });
        },
    }), [items.length, headerRowCount, columnCount, rowVirtualizer]);

    const virtualRows = rowVirtualizer.getVirtualItems();

    // 基于虚拟行索引做触底检测，避免在滚动帧中同步读取 scrollHeight/scrollTop 引发强制回流
    let lastVisibleItemRow = -1;
    for (const row of virtualRows) {
        const idx = row.index - headerRowCount;
        if (idx >= 0 && idx < itemRowCount && idx > lastVisibleItemRow) {
            lastVisibleItemRow = idx;
        }
    }

    useEffect(() => {
        // 清空数据或关闭回调时重置；不在加载态切换时无条件重置，防止下一页失败或空增页触发无限请求风暴
        if (!onReachEnd || itemRowCount === 0 || lastVisibleItemRow < 0) {
            reachEndTriggeredRowCountRef.current = null;
            return;
        }

        const isNearEnd = lastVisibleItemRow >= itemRowCount - 1 - reachEndOffset;
        if (!isNearEnd) {
            reachEndTriggeredRowCountRef.current = null;
            return;
        }
        if (!reachEndEnabled) return;
        if (reachEndTriggeredRowCountRef.current === itemRowCount) return;

        reachEndTriggeredRowCountRef.current = itemRowCount;
        onReachEnd();
    }, [onReachEnd, reachEndEnabled, itemRowCount, reachEndOffset, lastVisibleItemRow]);

    return (
        <div className="relative h-full min-h-0 w-full overflow-hidden rounded-t-2xl sm:rounded-t-3xl">
            <div
                ref={containerRef}
                onScroll={onScroll ? (event) => {
                    const target = event.currentTarget;
                    onScroll({
                        scrollTop: target.scrollTop,
                        scrollHeight: target.scrollHeight,
                        clientHeight: target.clientHeight,
                    });
                } : undefined}
                className="relative h-full w-full overflow-y-auto overscroll-y-contain touch-pan-y pb-[calc(4.75rem+env(safe-area-inset-bottom))] md:pb-4 [-webkit-overflow-scrolling:touch]"
            >
                {rowCount === 0 ? null : (
                    <div className="relative w-full" style={{ height: `${rowVirtualizer.getTotalSize()}px` }}>
                        {virtualRows.map((virtualRow) => {
                            if (hasHeaderRow && virtualRow.index === 0) {
                                return (
                                    <div
                                        key={virtualRow.key}
                                        data-index={virtualRow.index}
                                        ref={rowVirtualizer.measureElement}
                                        className="absolute left-0 top-0 w-full"
                                        style={{
                                            transform: `translateY(${virtualRow.start}px)`,
                                            contain: 'layout',
                                        }}
                                    >
                                        {header}
                                    </div>
                                );
                            }

                            const itemRowIndex = virtualRow.index - headerRowCount;

                            if (hasFooterRow && itemRowIndex === itemRowCount) {
                                return (
                                    <div
                                        key={virtualRow.key}
                                        data-index={virtualRow.index}
                                        ref={rowVirtualizer.measureElement}
                                        className="absolute left-0 top-0 w-full"
                                        style={{
                                            transform: `translateY(${virtualRow.start}px)`,
                                            contain: 'layout',
                                        }}
                                    >
                                        {footer}
                                    </div>
                                );
                            }

                            const rowStartIndex = itemRowIndex * columnCount;
                            const rowEndIndex = Math.min(rowStartIndex + columnCount, items.length);
                            const rowPaddingBottom = itemRowIndex === itemRowCount - 1 && !hasFooterRow ? 0 : gap;

                            return (
                                <div
                                    key={virtualRow.key}
                                    data-index={virtualRow.index}
                                    ref={rowVirtualizer.measureElement}
                                    className="absolute left-0 top-0 w-full"
                                    style={{
                                        transform: `translateY(${virtualRow.start}px)`,
                                        contain: 'layout',
                                    }}
                                >
                                    <VirtualizedRowContent
                                        items={items}
                                        rowStartIndex={rowStartIndex}
                                        rowEndIndex={rowEndIndex}
                                        columnCount={columnCount}
                                        gap={gap}
                                        rowPaddingBottom={rowPaddingBottom}
                                        getItemKey={getItemKey}
                                        renderItem={renderItem}
                                    />
                                </div>
                            );
                        })}
                    </div>
                )}
            </div>
        </div>
    );
}
