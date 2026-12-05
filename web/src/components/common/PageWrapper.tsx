'use client';

import { motion, AnimatePresence } from 'motion/react';
import { ReactNode, isValidElement, Children } from 'react';
import { EASING } from '@/lib/animations/fluid-transitions';
import { useIsMobile } from '@/hooks/use-mobile';

interface PageWrapperProps {
  children: ReactNode;
  className?: string;
  childLayout?: boolean;
  animateChildren?: boolean;
}

/**
 * 计算递减延迟 - 前几个元素延迟明显，后续快速收敛
 * 使用对数函数让延迟在前几个元素后迅速趋于平稳
 * 例如: [0, 0.08, 0.14, 0.18, 0.21, 0.24, ...] 最大约 0.4s
 */
function getDiminishingDelay(index: number): number {
  if (index === 0) return 0;
  return Math.min(0.08 * Math.log2(index + 1), 0.4);
}

/**
 * 通用页面包装器：
 * - 保持桌面端与移动端 DOM 拓扑一致（避免断点变化导致子树重挂载）
 * - 移动端自动关闭 layout 与进场 stagger 延迟，直出内容零等待
 */
export function PageWrapper({
  children,
  className = 'space-y-6',
  childLayout = true,
  animateChildren = true,
}: PageWrapperProps) {
  const isMobile = useIsMobile();
  const childArray = Children.toArray(children);

  if (!animateChildren) {
    return <motion.div className={className}>{children}</motion.div>;
  }

  return (
    <motion.div className={className}>
      <AnimatePresence initial={!isMobile}>
        {childArray.map((child, index) => {
          const key = isValidElement(child) ? child.key : index;

          return (
            <motion.div
              key={key}
              initial={isMobile ? false : { opacity: 0, y: 20 }}
              animate={{ opacity: 1, y: 0 }}
              exit={
                isMobile
                  ? { opacity: 0, transition: { duration: 0 } }
                  : {
                      opacity: 0,
                      scale: 0.95,
                      transition: { duration: 0.25 },
                    }
              }
              transition={
                isMobile
                  ? { duration: 0 }
                  : {
                      duration: 0.4,
                      ease: EASING.easeOutExpo,
                      delay: getDiminishingDelay(index),
                    }
              }
              layout={isMobile ? false : childLayout}
            >
              {child}
            </motion.div>
          );
        })}
      </AnimatePresence>
    </motion.div>
  );
}
