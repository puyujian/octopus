'use client';

import dayjs from 'dayjs';
import {
    Bar,
    CartesianGrid,
    ComposedChart,
    Legend,
    Line,
    ResponsiveContainer,
    Tooltip as RechartsTooltip,
    XAxis,
    YAxis,
} from 'recharts';

export interface SiteChannelTrendPoint {
    time: number;
    success: number;
    failure: number;
    total: number;
    successRate: number | null;
}

interface SiteChannelTrendChartProps {
    data: SiteChannelTrendPoint[];
    bucketSpan: number;
    labels: {
        requests: string;
        successRate: string;
        success: string;
        failure: string;
    };
}

export default function SiteChannelTrendChart({
    data,
    bucketSpan,
    labels,
}: SiteChannelTrendChartProps) {
    const formatBucketTime = (time: number) => {
        const d = dayjs(time * 1000);
        if (bucketSpan >= 7 * 86400) return d.format('YY-MM-DD');
        if (bucketSpan >= 86400) return d.format('MM-DD');
        if (bucketSpan >= 3600) return d.format('MM-DD HH:mm');
        return d.format('HH:mm');
    };

    return (
        <div className="rounded-xl border border-border/60 bg-background/70 p-2">
            <div className="h-36 w-full">
                <ResponsiveContainer width="100%" height="100%">
                    <ComposedChart data={data} margin={{ top: 8, right: 8, bottom: 4, left: 4 }}>
                        <defs>
                            <linearGradient id="fillSiteChannelBar" x1="0" y1="0" x2="0" y2="1">
                                <stop offset="5%" stopColor="var(--chart-2)" stopOpacity={0.55} />
                                <stop offset="95%" stopColor="var(--chart-2)" stopOpacity={0.15} />
                            </linearGradient>
                        </defs>
                        <CartesianGrid strokeDasharray="3 3" vertical={false} className="stroke-border/50" />
                        <XAxis
                            dataKey="time"
                            tickFormatter={formatBucketTime}
                            tick={{ fontSize: 10 }}
                            tickLine={false}
                            axisLine={false}
                            minTickGap={24}
                        />
                        <YAxis
                            yAxisId="rate"
                            domain={[0, 100]}
                            tick={{ fontSize: 10 }}
                            tickFormatter={(v) => `${v}%`}
                            tickLine={false}
                            axisLine={false}
                            width={32}
                        />
                        <YAxis
                            yAxisId="count"
                            orientation="right"
                            tick={{ fontSize: 10 }}
                            tickLine={false}
                            axisLine={false}
                            width={24}
                            allowDecimals={false}
                        />
                        <Legend
                            iconType="circle"
                            iconSize={7}
                            height={14}
                            wrapperStyle={{ fontSize: 10, paddingTop: 2, lineHeight: '14px' }}
                        />
                        <RechartsTooltip
                            cursor={{ fill: 'var(--muted)', fillOpacity: 0.4 }}
                            content={({ active, payload }) => {
                                if (!active || !payload || payload.length === 0) return null;
                                const point = payload[0].payload as SiteChannelTrendPoint;
                                return (
                                    <div className="rounded-lg border border-border/70 bg-popover/95 px-3 py-2 text-[11px] shadow-md backdrop-blur">
                                        <div className="font-medium text-foreground">{formatBucketTime(point.time)}</div>
                                        <div className="mt-1 flex items-center gap-3 text-muted-foreground">
                                            <span className="text-emerald-600 dark:text-emerald-300">
                                                {labels.success} {point.success}
                                            </span>
                                            <span className="text-destructive">
                                                {labels.failure} {point.failure}
                                            </span>
                                        </div>
                                        <div className="text-muted-foreground">
                                            {labels.successRate} {point.successRate === null ? '—' : `${point.successRate}%`}
                                        </div>
                                    </div>
                                );
                            }}
                        />
                        <Bar
                            yAxisId="count"
                            dataKey="total"
                            name={labels.requests}
                            fill="url(#fillSiteChannelBar)"
                            radius={[2, 2, 0, 0]}
                            isAnimationActive={false}
                        />
                        <Line
                            yAxisId="rate"
                            type="monotone"
                            dataKey="successRate"
                            name={labels.successRate}
                            stroke="var(--chart-1)"
                            strokeWidth={2}
                            dot={{ r: 2, fill: 'var(--chart-1)', stroke: 'var(--chart-1)' }}
                            activeDot={{ r: 3 }}
                            connectNulls
                            isAnimationActive={false}
                        />
                    </ComposedChart>
                </ResponsiveContainer>
            </div>
        </div>
    );
}
