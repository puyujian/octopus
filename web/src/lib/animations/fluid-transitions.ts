import type { Variants } from 'motion/react';

// 缓动函数
export const EASING = {
    easeOutCubic: [0.25, 0.46, 0.45, 0.94] as const,
    easeOutExpo: [0.16, 1, 0.3, 1] as const,
    easeInOutCubic: [0.65, 0, 0.35, 1] as const,
    easeOutQuart: [0.25, 1, 0.5, 1] as const,
} as const;

// Spring 配置
export const SPRING = {
    smooth: {
        type: "spring" as const,
        stiffness: 80,
        damping: 20,
        mass: 1.2,
    },
    gentle: {
        type: "spring" as const,
        stiffness: 70,
        damping: 18,
        mass: 1.5,
    },
    bouncy: {
        type: "spring" as const,
        stiffness: 100,
        damping: 15,
        mass: 1,
    },
    // 移动端与交互控件专用的干脆弹性（底栏滑块、分段切换、图标微弹）
    snappy: {
        type: "spring" as const,
        stiffness: 420,
        damping: 32,
        mass: 0.75,
    },
    // 弹窗 / 抽屉 / 详情面板弹性入场
    sheet: {
        type: "spring" as const,
        stiffness: 340,
        damping: 30,
        mass: 0.9,
    },
} as const;

export const MOBILE_PAGE_TRANSITION = {
    duration: 0.22,
    ease: EASING.easeOutExpo,
} as const;

/**
 * 磁性吸附进入动画
 */
export const ENTRANCE_VARIANTS = {
    // 导航栏进入（仅使用 GPU 合成属性，避免移动端 filter blur 掉帧）
    navbar: {
        initial: {
            opacity: 0,
            scale: 0.9,
        },
        animate: {
            opacity: 1,
            scale: 1,
            transition: SPRING.smooth,
        },
    } as Variants,

    // 主内容进入
    content: {
        initial: {
            scale: 0.98,
            opacity: 0,
        },
        animate: {
            scale: 1,
            opacity: 1,
            transition: {
                duration: 0.28,
                ease: EASING.easeOutExpo,
            },
        },
    } as Variants,

    // 头部进入
    header: {
        initial: {
            y: 24,
            opacity: 0,
        },
        animate: {
            y: 0,
            opacity: 1,
            transition: {
                duration: 0.35,
                ease: EASING.easeOutExpo,
                delay: 0.05,
            },
        },
    } as Variants,

};

