'use client';

import { Area, AreaChart, CartesianGrid, XAxis, YAxis } from 'recharts';
import { ChartContainer, ChartTooltip, ChartTooltipContent, type ChartConfig } from '@/components/ui/chart';
import { formatMoney } from '@/lib/utils';

export interface CostChartPoint {
    date: string;
    total_cost: number;
}

export default function CostAreaChart({
    data,
    config,
}: {
    data: CostChartPoint[];
    config: ChartConfig;
}) {
    return (
        <ChartContainer config={config} className="h-40 w-full">
            <AreaChart accessibilityLayer data={data}>
                <defs>
                    <linearGradient id="fillCost" x1="0" y1="0" x2="0" y2="1">
                        <stop offset="5%" stopColor="var(--chart-1)" stopOpacity={0.35} />
                        <stop offset="95%" stopColor="var(--chart-1)" stopOpacity={0.05} />
                    </linearGradient>
                </defs>
                <CartesianGrid strokeDasharray="3 3" vertical={false} />
                <XAxis dataKey="date" tickLine={false} axisLine={false} />
                <YAxis
                    tickLine={false}
                    axisLine={false}
                    tickFormatter={(value) => {
                        const formatted = formatMoney(value);
                        return `${formatted.formatted.value}${formatted.formatted.unit}`;
                    }}
                />
                <ChartTooltip cursor={false} content={<ChartTooltipContent indicator="line" />} />
                <Area
                    isAnimationActive={false}
                    type="monotone"
                    dataKey="total_cost"
                    stroke="var(--chart-1)"
                    fill="url(#fillCost)"
                />
            </AreaChart>
        </ChartContainer>
    );
}
