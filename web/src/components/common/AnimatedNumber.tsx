'use client';

import { useEffect, useLayoutEffect, useMemo, useRef } from 'react';
import { animate } from 'motion/react';
import { useLocale } from 'next-intl';

const useIsomorphicLayoutEffect = typeof window !== 'undefined' ? useLayoutEffect : useEffect;

interface AnimatedNumberProps {
    value: string | number | undefined;
    duration?: number;
}

export function AnimatedNumber({ value, duration = 600 }: AnimatedNumberProps) {
    const locale = useLocale();
    const spanRef = useRef<HTMLSpanElement | null>(null);
    const prevValueRef = useRef<number | null>(null);

    const parsed = useMemo(() => {
        if (value === undefined || value === null || value === '-') {
            return { valid: false as const, numeric: 0, decimalPlaces: 0 };
        }
        const numeric = typeof value === 'string'
            ? parseFloat(value.replace(/,/g, ''))
            : value;
        if (!Number.isFinite(numeric)) {
            return { valid: false as const, numeric: 0, decimalPlaces: 0 };
        }
        const shouldShowDecimals = typeof value === 'string' && value.includes('.');
        return { valid: true as const, numeric, decimalPlaces: shouldShowDecimals ? 2 : 0 };
    }, [value]);

    const formatter = useMemo(
        () => new Intl.NumberFormat(locale || undefined, {
            minimumFractionDigits: parsed.decimalPlaces,
            maximumFractionDigits: parsed.decimalPlaces,
        }),
        [locale, parsed.decimalPlaces]
    );

    useIsomorphicLayoutEffect(() => {
        const el = spanRef.current;
        if (!el) return;

        if (!parsed.valid) {
            prevValueRef.current = null;
            el.textContent = '-';
            return;
        }

        const prefersReduced =
            typeof window !== 'undefined' &&
            window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;

        const startValue = prevValueRef.current ?? 0;

        if (prefersReduced || duration <= 0 || startValue === parsed.numeric) {
            prevValueRef.current = parsed.numeric;
            el.textContent = formatter.format(parsed.numeric);
            return;
        }

        // 在浏览器绘制前先写入起点值，避免 React 提交目标值导致“最终值 -> 旧值 -> 最终值”闪跳
        el.textContent = formatter.format(startValue);

        const controls = animate(startValue, parsed.numeric, {
            duration: duration / 1000,
            ease: 'easeOut',
            onUpdate: (latest) => {
                prevValueRef.current = latest;
                if (spanRef.current) {
                    spanRef.current.textContent = formatter.format(latest);
                }
            },
            onComplete: () => {
                prevValueRef.current = parsed.numeric;
                if (spanRef.current) {
                    spanRef.current.textContent = formatter.format(parsed.numeric);
                }
            },
        });

        return () => controls.stop();
    }, [parsed, duration, formatter]);

    // 始终渲染同一个带 ref 的 span，不在 React children 中写入动态目标值以避免闪跳
    return <span ref={spanRef} />;
}
