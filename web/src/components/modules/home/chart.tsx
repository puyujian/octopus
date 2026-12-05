'use client';

import { lazy, Suspense, useMemo } from 'react';
import { useStatsCache, useStatsDaily, useStatsHourly, useStatsTotal } from '@/api/endpoints/stats';
import { useTranslations } from 'next-intl';
import { formatCount, formatMoney, formatTime } from '@/lib/utils';
import dayjs from 'dayjs';
import { AnimatedNumber } from '@/components/common/AnimatedNumber';
import { Tabs, TabsList, TabsTrigger } from '@/components/animate-ui/components/animate/tabs';
import { useHomeViewStore, type ChartPeriod } from '@/components/modules/home/store';

const CostAreaChart = lazy(() => import('./CostAreaChart'));

type Formatted = { value: string; unit: string };

type MetricsRow = {
    requests: Formatted;
    tokens: Formatted;
    waitTime: Formatted;
};

type HeroValue = {
    value: string | undefined;
    unit: string;
};

type ChartPoint = { date: string; total_cost: number };

const PERIOD_KEY: Record<ChartPeriod, 'today' | 'last7Days' | 'last30Days' | 'allTime'> = {
    '1': 'today',
    '7': 'last7Days',
    '30': 'last30Days',
    all: 'allTime',
};

export function StatsChart() {
    const t = useTranslations('home.summary');

    const period = useHomeViewStore((state) => state.chartPeriod);
    const setChartPeriod = useHomeViewStore((state) => state.setChartPeriod);

    const { data: statsTotal } = useStatsTotal({ enabled: period === 'all' });
    const { data: statsDaily } = useStatsDaily();
    const { data: statsHourly } = useStatsHourly({ enabled: period === '1' });
    const { data: cacheUsage } = useStatsCache(period);
    const cacheHitRate = cacheUsage && cacheUsage.input_tokens > 0
        ? { value: (cacheUsage.cache_read_tokens * 100 / cacheUsage.input_tokens).toFixed(2), unit: '%' }
        : undefined;

    const sortedDaily = useMemo(() => {
        if (!statsDaily) return [];
        return [...statsDaily].sort((a, b) => a.date.localeCompare(b.date));
    }, [statsDaily]);

    const { hero, metrics, chartData } = useMemo<{
        hero: HeroValue;
        metrics: MetricsRow;
        chartData: ChartPoint[];
    }>(() => {
        const emptyMetrics: MetricsRow = {
            requests: formatCount(0).formatted,
            tokens: formatCount(0).formatted,
            waitTime: formatTime(0).formatted,
        };
        const emptyHero: HeroValue = { value: undefined, unit: '' };

        if (period === 'all') {
            // 累计档：优先使用 statsTotal；否则 fallback 到 statsDaily 全量聚合
            const points: ChartPoint[] = sortedDaily.map((stat) => ({
                date: dayjs(stat.date).format('MM/DD'),
                total_cost: stat.total_cost.raw,
            }));

            if (statsTotal) {
                return {
                    hero: {
                        value: statsTotal.total_cost.formatted.value,
                        unit: statsTotal.total_cost.formatted.unit,
                    },
                    metrics: {
                        requests: statsTotal.request_count.formatted,
                        tokens: statsTotal.total_token.formatted,
                        waitTime: statsTotal.wait_time.formatted,
                    },
                    chartData: points,
                };
            }

            if (sortedDaily.length === 0) {
                return { hero: emptyHero, metrics: emptyMetrics, chartData: [] };
            }

            const cost = sortedDaily.reduce((acc, s) => acc + s.total_cost.raw, 0);
            const requests = sortedDaily.reduce((acc, s) => acc + s.request_count.raw, 0);
            const tokens = sortedDaily.reduce((acc, s) => acc + s.total_token.raw, 0);
            const wait = sortedDaily.reduce((acc, s) => acc + s.wait_time.raw, 0);
            const costFmt = formatMoney(cost).formatted;
            return {
                hero: { value: costFmt.value, unit: costFmt.unit },
                metrics: {
                    requests: formatCount(requests).formatted,
                    tokens: formatCount(tokens).formatted,
                    waitTime: formatTime(wait).formatted,
                },
                chartData: points,
            };
        }

        if (period === '1') {
            // 今日档：聚合 statsHourly
            if (!statsHourly) {
                return { hero: emptyHero, metrics: emptyMetrics, chartData: [] };
            }
            const points: ChartPoint[] = statsHourly.map((stat) => ({
                date: `${stat.hour}:00`,
                total_cost: stat.total_cost.raw,
            }));
            const cost = statsHourly.reduce((acc, s) => acc + s.total_cost.raw, 0);
            const requests = statsHourly.reduce((acc, s) => acc + s.request_count.raw, 0);
            const tokens = statsHourly.reduce((acc, s) => acc + s.total_token.raw, 0);
            const wait = statsHourly.reduce((acc, s) => acc + s.wait_time.raw, 0);
            const costFmt = formatMoney(cost).formatted;
            return {
                hero: { value: costFmt.value, unit: costFmt.unit },
                metrics: {
                    requests: formatCount(requests).formatted,
                    tokens: formatCount(tokens).formatted,
                    waitTime: formatTime(wait).formatted,
                },
                chartData: points,
            };
        }

        // 7 / 30 天：聚合 statsDaily
        const days = Number(period);
        const recent = sortedDaily.slice(-days);
        const points: ChartPoint[] = recent.map((stat) => ({
            date: dayjs(stat.date).format('MM/DD'),
            total_cost: stat.total_cost.raw,
        }));

        if (recent.length === 0) {
            return { hero: emptyHero, metrics: emptyMetrics, chartData: [] };
        }

        const cost = recent.reduce((acc, s) => acc + s.total_cost.raw, 0);
        const requests = recent.reduce((acc, s) => acc + s.request_count.raw, 0);
        const tokens = recent.reduce((acc, s) => acc + s.total_token.raw, 0);
        const wait = recent.reduce((acc, s) => acc + s.wait_time.raw, 0);
        const costFmt = formatMoney(cost).formatted;
        return {
            hero: { value: costFmt.value, unit: costFmt.unit },
            metrics: {
                requests: formatCount(requests).formatted,
                tokens: formatCount(tokens).formatted,
                waitTime: formatTime(wait).formatted,
            },
            chartData: points,
        };
    }, [period, statsTotal, statsHourly, sortedDaily]);

    const chartConfig = useMemo(
        () => ({
            total_cost: { label: t('headline.allTime') },
        }),
        [t]
    );

    // hero unit 处理：formatMoney 返回 unit 形如 '$' / 'K$' / 'M$' / 'B$'
    // 展示时 $ 前置、其余单位（K/M/B）后置。
    const heroUnitSuffix = useMemo(() => {
        if (!hero.unit) return '';
        // 去掉结尾 $ 留下数量级字符
        if (hero.unit === '$') return '';
        return hero.unit.replace(/\$$/, '');
    }, [hero.unit]);

    return (
        <section className="rounded-2xl sm:rounded-3xl bg-card border-border border text-card-foreground shadow-sm">
            {/* Header: hero + tabs */}
            <header className="px-4 pt-4 pb-3 sm:px-5 sm:pt-5 sm:pb-4 flex flex-col gap-3 sm:gap-4 md:flex-row md:items-start md:justify-between">
                <div>
                    <p className="text-xs text-muted-foreground">{t(`headline.${PERIOD_KEY[period]}`)}</p>
                    <p className="mt-1 text-3xl sm:text-4xl md:text-5xl font-semibold tabular-nums tracking-tight">
                        {hero.value === undefined ? (
                            <span className="text-muted-foreground">—</span>
                        ) : (
                            <>
                                <span className="text-muted-foreground text-xl sm:text-2xl mr-1">$</span>
                                <AnimatedNumber value={hero.value} />
                                {heroUnitSuffix && (
                                    <span className="ml-1 text-lg sm:text-xl text-muted-foreground">{heroUnitSuffix}</span>
                                )}
                            </>
                        )}
                    </p>
                </div>
                <Tabs value={period} onValueChange={(v) => setChartPeriod(v as ChartPeriod)} className="w-full md:w-auto">
                    <TabsList className="grid w-full grid-cols-4 md:inline-flex md:w-auto">
                        <TabsTrigger value="1" className="px-1.5 text-xs sm:px-3 sm:text-sm">{t('periods.today')}</TabsTrigger>
                        <TabsTrigger value="7" className="px-1.5 text-xs sm:px-3 sm:text-sm">{t('periods.last7Days')}</TabsTrigger>
                        <TabsTrigger value="30" className="px-1.5 text-xs sm:px-3 sm:text-sm">{t('periods.last30Days')}</TabsTrigger>
                        <TabsTrigger value="all" className="px-1.5 text-xs sm:px-3 sm:text-sm">{t('periods.allTime')}</TabsTrigger>
                    </TabsList>
                </Tabs>
            </header>

            {/* Metrics row */}
            <div className="mx-4 sm:mx-5 grid grid-cols-2 gap-x-3 gap-y-2.5 border-t border-border/60 py-3 text-sm tabular-nums sm:flex sm:flex-wrap sm:items-baseline sm:gap-x-5 sm:gap-y-2">
                <StatItem label={t('metrics.requests')} value={metrics.requests} />
                <span className="hidden h-4 w-px bg-border/60 sm:block" />
                <StatItem label={t('metrics.tokens')} value={metrics.tokens} />
                <span className="hidden h-4 w-px bg-border/60 sm:block" />
                <StatItem label={t('metrics.waitTime')} value={metrics.waitTime} />
                <span className="hidden h-4 w-px bg-border/60 sm:block" />
                <StatItem
                    label={t('metrics.cacheHits')}
                    value={cacheHitRate ? formatCount(cacheUsage?.cache_read_tokens).formatted : undefined}
                    title={t('metrics.cacheScope')}
                />
                <StatItem label={t('metrics.cacheHitRate')} value={cacheHitRate} title={t('metrics.cacheScope')} />
            </div>

            {/* Area chart — only total_cost */}
            <Suspense fallback={<div className="h-40 w-full animate-pulse rounded-b-2xl sm:rounded-b-3xl bg-muted/30" />}>
                <CostAreaChart data={chartData} config={chartConfig} />
            </Suspense>
        </section>
    );
}

function StatItem({ label, value, title }: { label: string; value: Formatted | undefined; title?: string }) {
    return (
        <div className="flex flex-col gap-0.5 sm:flex-row sm:items-baseline sm:gap-1.5 min-w-0" title={title}>
            <span className="truncate text-[11px] sm:text-xs text-muted-foreground">{label}</span>
            <span className="font-medium text-sm">
                {value ? (
                    <>
                        <AnimatedNumber value={value.value} />
                        {value.unit && (
                            <span className="ml-0.5 text-xs text-muted-foreground">{value.unit}</span>
                        )}
                    </>
                ) : (
                    <span className="text-muted-foreground">—</span>
                )}
            </span>
        </div>
    );
}
