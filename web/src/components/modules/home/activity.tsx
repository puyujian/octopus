'use client';

import { useStatsDaily, type StatsDailyFormatted } from '@/api/endpoints/stats';
import { Fragment, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { AnimatePresence, motion } from 'motion/react';
import { useTranslations } from 'next-intl';
import { X } from 'lucide-react';
import dayjs from 'dayjs';
import { useIsCoarseOrSmallScreen, useIsMobile } from '@/hooks/use-mobile';
import { EASING } from '@/lib/animations/fluid-transitions';
import { cn } from '@/lib/utils';

interface StatsDailyData {
    dateStr: string;
    isFuture: boolean;
    formatted: StatsDailyFormatted | null;
}

const ACTIVITY_LEVELS = [
    { min: 5000, level: 4 },
    { min: 2000, level: 3 },
    { min: 1000, level: 2 },
    { min: 1, level: 1 }
];

const MOBILE_COMPACT_WEEKS = 20;
const FULL_YEAR_WEEKS = 54;

function getActivityLevel(value: number): number {
    if (value === 0) return 0;
    return ACTIVITY_LEVELS.find(level => value >= level.min)?.level || 1;
}

function formatDateLabel(dateStr: string): string {
    const parsed = dayjs(dateStr, 'YYYYMMDD');
    return parsed.isValid() ? parsed.format('YYYY-MM-DD') : dateStr;
}

export function Activity() {
    const { data: statsDailyFormatted, isLoading } = useStatsDaily();
    const scrollRef = useRef<HTMLDivElement>(null);
    const t = useTranslations('home.activity');
    const isMobile = useIsMobile();
    const isTouchLike = useIsCoarseOrSmallScreen();

    const [showFullYear, setShowFullYear] = useState(false);
    const [selectedDay, setSelectedDay] = useState<StatsDailyData | null>(null);
    const [tooltip, setTooltip] = useState<{ day: StatsDailyData; x: number; y: number; visible: boolean } | null>(null);

    const days = useMemo(() => {
        if (!statsDailyFormatted) return [];
        const formattedMap = new Map(statsDailyFormatted.map(stat => [stat.date, stat]));

        const today = dayjs();
        const startDate = today.subtract(today.day() + (FULL_YEAR_WEEKS - 1) * 7, 'day');

        const result: StatsDailyData[] = [];

        for (let i = 0; i < FULL_YEAR_WEEKS * 7; i++) {
            const currentDate = startDate.add(i, 'day');
            const dateStr = currentDate.format('YYYYMMDD');

            result.push({
                dateStr,
                isFuture: currentDate.isAfter(today, 'day'),
                formatted: formattedMap.get(dateStr) || null
            });
        }

        return result;
    }, [statsDailyFormatted]);

    const compactMode = isMobile && !showFullYear;
    const visibleDays = useMemo(() => {
        if (!compactMode || days.length <= MOBILE_COMPACT_WEEKS * 7) return days;
        return days.slice(days.length - MOBILE_COMPACT_WEEKS * 7);
    }, [compactMode, days]);

    const rangeLabel = useMemo(() => {
        if (visibleDays.length === 0) return '';
        const first = visibleDays[0];
        let last = visibleDays[visibleDays.length - 1];
        for (let i = visibleDays.length - 1; i >= 0; i--) {
            if (!visibleDays[i].isFuture) {
                last = visibleDays[i];
                break;
            }
        }
        const start = dayjs(first.dateStr, 'YYYYMMDD');
        const end = dayjs(last.dateStr, 'YYYYMMDD');
        if (!start.isValid() || !end.isValid()) return '';
        return `${start.format('YYYY/MM')} – ${end.format('YYYY/MM')}`;
    }, [visibleDays]);

    useLayoutEffect(() => {
        if (compactMode) return;
        const scrollToRight = () => {
            if (scrollRef.current) {
                scrollRef.current.scrollLeft = scrollRef.current.scrollWidth;
            }
        };
        scrollToRight();
        window.addEventListener('resize', scrollToRight);
        return () => window.removeEventListener('resize', scrollToRight);
    }, [visibleDays.length, isLoading, compactMode]);

    return (
        <div className="rounded-2xl sm:rounded-3xl bg-card border-border border text-card-foreground shadow-sm">
            {isMobile && (
                <div className="flex items-center justify-between gap-2 px-4 pt-3 pb-1">
                    <span className="text-[11px] font-medium tabular-nums text-muted-foreground">
                        {rangeLabel}
                    </span>
                    <div className="inline-flex rounded-lg bg-muted/70 p-0.5 text-[11px] font-medium">
                        <button
                            type="button"
                            onClick={() => setShowFullYear(false)}
                            className={cn(
                                'rounded-md px-2 py-0.5 transition-colors',
                                !showFullYear ? 'bg-background text-foreground shadow-xs' : 'text-muted-foreground',
                            )}
                        >
                            20W
                        </button>
                        <button
                            type="button"
                            onClick={() => setShowFullYear(true)}
                            className={cn(
                                'rounded-md px-2 py-0.5 transition-colors',
                                showFullYear ? 'bg-background text-foreground shadow-xs' : 'text-muted-foreground',
                            )}
                        >
                            54W
                        </button>
                    </div>
                </div>
            )}

            <div
                ref={scrollRef}
                className={cn(
                    compactMode ? 'px-4 py-3' : 'overflow-x-auto overscroll-x-contain p-4',
                )}
            >
                <div className={compactMode ? 'w-full' : 'ml-auto w-fit'}>
                    <div
                        className="grid gap-1"
                        style={compactMode ? {
                            gridTemplateColumns: `repeat(${MOBILE_COMPACT_WEEKS}, minmax(0, 1fr))`,
                            gridTemplateRows: 'repeat(7, minmax(0, 1fr))',
                            gridAutoFlow: 'column',
                        } : {
                            gridTemplateColumns: `repeat(${FULL_YEAR_WEEKS}, 0.875rem)`,
                            gridTemplateRows: 'repeat(7, 0.875rem)',
                            gridAutoFlow: 'column',
                        }}
                    >
                        {visibleDays.map((day) => {
                            if (day.isFuture) {
                                return <div key={day.dateStr} className={compactMode ? 'aspect-square' : undefined} />;
                            }

                            const level = getActivityLevel(day.formatted?.request_count.raw ?? 0);
                            const isSelected = isTouchLike && selectedDay?.dateStr === day.dateStr;

                            return (
                                <button
                                    key={day.dateStr}
                                    type="button"
                                    aria-label={formatDateLabel(day.dateStr)}
                                    className={cn(
                                        'rounded-[3px] sm:rounded-sm cursor-pointer transition-transform duration-150 active:scale-125 sm:hover:scale-150 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring',
                                        compactMode && 'aspect-square w-full',
                                        isSelected && 'ring-2 ring-primary ring-offset-1 ring-offset-card scale-110',
                                    )}
                                    onClick={() => {
                                        if (!isTouchLike) return;
                                        setSelectedDay((prev) => (prev?.dateStr === day.dateStr ? null : day));
                                    }}
                                    onMouseEnter={!isTouchLike ? (e) => {
                                        const rect = e.currentTarget.getBoundingClientRect();
                                        setTooltip({ day, x: rect.left + rect.width / 2, y: rect.top, visible: true });
                                    } : undefined}
                                    onMouseLeave={!isTouchLike ? () => setTooltip(prev => prev ? { ...prev, visible: false } : null) : undefined}
                                    style={{ backgroundColor: level === 0 ? 'var(--muted)' : `color-mix(in oklch, var(--primary) ${level * 25}%, var(--muted))` }}
                                />
                            );
                        })}
                    </div>
                </div>
            </div>

            <AnimatePresence initial={false}>
                {isTouchLike && selectedDay && (
                    <motion.div
                        key="activity-selected-day"
                        initial={{ opacity: 0, height: 0, y: -4 }}
                        animate={{ opacity: 1, height: 'auto', y: 0 }}
                        exit={{ opacity: 0, height: 0, y: -4 }}
                        transition={{ duration: 0.22, ease: EASING.easeOutExpo }}
                        className="overflow-hidden"
                    >
                        <div className="mx-4 mb-3 rounded-xl border border-border/60 bg-muted/35 p-3 text-xs">
                            <div className="flex items-center justify-between gap-2">
                                <span className="font-semibold text-foreground tabular-nums">
                                    {formatDateLabel(selectedDay.dateStr)}
                                </span>
                                <button
                                    type="button"
                                    aria-label="Close"
                                    onClick={() => setSelectedDay(null)}
                                    className="rounded-md p-0.5 text-muted-foreground hover:text-foreground transition-[color,transform] duration-150 active:scale-90"
                                >
                                    <X className="size-3.5" />
                                </button>
                            </div>
                            {selectedDay.formatted ? (
                                <div className="mt-2 grid grid-cols-2 gap-x-3 gap-y-1.5 tabular-nums">
                                    {[
                                        { labelKey: 'requestCount', ...selectedDay.formatted.request_count },
                                        { labelKey: 'waitTime', ...selectedDay.formatted.wait_time },
                                        { labelKey: 'totalToken', ...selectedDay.formatted.total_token },
                                        { labelKey: 'totalCost', ...selectedDay.formatted.total_cost },
                                    ].map((item) => (
                                        <div key={item.labelKey} className="flex items-baseline justify-between gap-2">
                                            <span className="truncate text-muted-foreground">{t(item.labelKey)}</span>
                                            <span className="font-medium text-foreground shrink-0">
                                                {item.formatted.value}{item.formatted.unit}
                                            </span>
                                        </div>
                                    ))}
                                </div>
                            ) : (
                                <p className="mt-1.5 text-muted-foreground">{t('noData')}</p>
                            )}
                        </div>
                    </motion.div>
                )}
            </AnimatePresence>

            {!isTouchLike && tooltip && typeof document !== 'undefined' && createPortal(
                (() => {
                    const isLeft = tooltip.x < 200;
                    const isRight = tooltip.x > window.innerWidth - 200;
                    const isTop = tooltip.y < window.innerHeight / 2;
                    const tooltipDateLabel = formatDateLabel(tooltip.day.dateStr);

                    let transform = 'translate(-50%, 15%)';
                    if (!isTop && !isLeft && !isRight) {
                        transform = 'translate(-50%, -105%)';
                    } else if (isTop && isLeft) {
                        transform = 'translate(10%, 15%)';
                    } else if (isTop && isRight) {
                        transform = 'translate(-110%, 15%)';
                    } else if (!isTop && isLeft) {
                        transform = 'translate(10%, -105%)';
                    } else if (!isTop && isRight) {
                        transform = 'translate(-110%, -105%)';
                    }

                    return (
                        <div
                            className={`fixed z-50 w-fit min-w-max text-sm bg-background text-foreground border rounded-3xl p-3 transition-opacity duration-300 pointer-events-none ${tooltip.visible ? 'opacity-100' : 'opacity-0'}`}
                            style={{
                                left: tooltip.x,
                                top: tooltip.y,
                                transform
                            }}
                        >
                            <div className="space-y-2">
                                <p className="font-semibold text-foreground">{tooltipDateLabel}</p>
                                {tooltip.day.formatted ? (
                                    <div className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 items-center text-muted-foreground">
                                        {[
                                            { labelKey: 'requestCount', ...tooltip.day.formatted.request_count },
                                            { labelKey: 'waitTime', ...tooltip.day.formatted.wait_time },
                                            { labelKey: 'totalToken', ...tooltip.day.formatted.total_token },
                                            { labelKey: 'totalCost', ...tooltip.day.formatted.total_cost },
                                        ].map((item, index) => (
                                            <Fragment key={index}>
                                                <span className="wrap-break-word">{t(item.labelKey)}</span>
                                                <span className="text-foreground font-medium text-right">{item.formatted.value}{item.formatted.unit}</span>
                                            </Fragment>
                                        ))}
                                    </div>
                                ) : (
                                    <p className="text-muted-foreground">{t('noData')}</p>
                                )}
                            </div>
                        </div>
                    );
                })(),
                document.body
            )}
        </div>
    );
}
