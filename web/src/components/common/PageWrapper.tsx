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
 * 计算递减延迟 - 前几个元素延迟明显，后续快速收敛并控制在短时窗内
 */
function getDiminishingDelay(index: number): number {
  if (index === 0) return 0;
  return Math.min(0.04 * Math.log2(index + 1), 0.16);
}

/**
 * 通用页面包装器：
 * - 保持桌面端与移动端 DOM 拓扑及首帧合成动画参数一致，避免水合首帧跑桌面长延迟动画
 * - 仅使用纯 GPU 合成属性（opacity + translateY），移动端始终关闭 layout 测量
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
      <AnimatePresence initial={true}>
        {childArray.map((child, index) => {
          const key = isValidElement(child) ? child.key : index;

          return (
            <motion.div
              key={key}
              initial={{ opacity: 0, y: 12 }}
              animate={{ opacity: 1, y: 0 }}
              exit={{
                opacity: 0,
                scale: 0.98,
                transition: { duration: 0.16 },
              }}
              transition={{
                duration: 0.26,
                ease: EASING.easeOutExpo,
                delay: getDiminishingDelay(index),
              }}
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
