'use client';

import React, {
  useCallback,
  useContext,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from 'react';
import {
  motion,
  AnimatePresence,
  MotionConfig,
  Transition,
  Variant,
} from 'motion/react';
import { createPortal } from 'react-dom';
import { cn } from '@/lib/utils';
import { XIcon } from 'lucide-react';
import useClickOutside from '@/hooks/useClickOutside';
import { useIsCoarseOrSmallScreen } from '@/hooks/use-mobile';
import { SPRING } from '@/lib/animations/fluid-transitions';

const PORTAL_IGNORED_SLOTS = [
  'select-content',
  'popover-content',
  'hover-card-content',
  'dialog-content',
  'dialog-overlay',
  'alert-dialog-content',
  'alert-dialog-overlay',
] as const;

let bodyScrollLockCount = 0;

function lockBodyScroll() {
  bodyScrollLockCount += 1;
  if (bodyScrollLockCount === 1) {
    document.body.classList.add('overflow-hidden');
  }
}

function unlockBodyScroll() {
  bodyScrollLockCount = Math.max(0, bodyScrollLockCount - 1);
  if (bodyScrollLockCount === 0) {
    document.body.classList.remove('overflow-hidden');
  }
}

export type MorphingDialogContextType = {
  isOpen: boolean;
  setIsOpen: React.Dispatch<React.SetStateAction<boolean>>;
  uniqueId: string;
  triggerRef: React.RefObject<HTMLDivElement | null>;
  returnFocusRef?: React.RefObject<HTMLElement | null>;
  layoutAnimationEnabled: boolean;
  portalActive: boolean;
  markPortalActive: () => void;
  handleExitComplete: () => void;
};

const MorphingDialogContext =
  React.createContext<MorphingDialogContextType | null>(null);

function useMorphingDialog() {
  const context = useContext(MorphingDialogContext);
  if (!context) {
    throw new Error(
      'useMorphingDialog must be used within a MorphingDialogProvider'
    );
  }
  return context;
}

export type MorphingDialogProviderProps = {
  children: React.ReactNode;
  transition?: Transition;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  onExitComplete?: () => void;
  disableLayoutAnimation?: boolean;
  returnFocusRef?: React.RefObject<HTMLElement | null>;
};

function MorphingDialogProvider({
  children,
  transition,
  open: controlledOpen,
  onOpenChange,
  onExitComplete,
  disableLayoutAnimation = false,
  returnFocusRef,
}: MorphingDialogProviderProps) {
  const [uncontrolledOpen, setUncontrolledOpen] = useState(false);
  const isControlled = controlledOpen !== undefined;
  const isOpen = isControlled ? (controlledOpen as boolean) : uncontrolledOpen;
  const [portalActive, setPortalActive] = useState(Boolean(controlledOpen));
  const isOpenRef = useRef(isOpen);
  const onExitCompleteRef = useRef(onExitComplete);
  const uniqueId = useId();
  const triggerRef = useRef<HTMLDivElement>(null!);
  const isCoarseOrSmall = useIsCoarseOrSmallScreen();
  const layoutAnimationEnabled = !disableLayoutAnimation && !isCoarseOrSmall;

  useEffect(() => {
    isOpenRef.current = isOpen;
  }, [isOpen]);

  useEffect(() => {
    onExitCompleteRef.current = onExitComplete;
  }, [onExitComplete]);

  const markPortalActive = useCallback(() => {
    setPortalActive(true);
  }, []);

  const handleExitComplete = useCallback(() => {
    if (!isOpenRef.current) {
      setPortalActive(false);
      onExitCompleteRef.current?.();
    }
  }, []);

  const setIsOpen = useCallback<React.Dispatch<React.SetStateAction<boolean>>>(
    (value) => {
      // 非受控：直接交给 setUncontrolledOpen，由 React 基于最新 state 计算，
      // 避免 useCallback 闭包捕获到陈旧的 uncontrolledOpen
      if (!isControlled) {
        const nextEstimate =
          typeof value === 'function'
            ? (value as (p: boolean) => boolean)(isOpenRef.current)
            : value;
        if (nextEstimate) {
          setPortalActive(true);
        }
        setUncontrolledOpen(value);
        return;
      }
      // 受控：基于 controlledOpen 计算下一个值并通知外部
      const current = controlledOpen as boolean;
      const next =
        typeof value === 'function'
          ? (value as (prev: boolean) => boolean)(current)
          : value;
      if (next) {
        setPortalActive(true);
      }
      if (next !== current) onOpenChange?.(next);
    },
    [isControlled, controlledOpen, onOpenChange]
  );

  const contextValue = useMemo(
    () => ({
      isOpen,
      setIsOpen,
      uniqueId,
      triggerRef,
      returnFocusRef,
      layoutAnimationEnabled,
      portalActive,
      markPortalActive,
      handleExitComplete,
    }),
    [
      isOpen,
      setIsOpen,
      uniqueId,
      returnFocusRef,
      layoutAnimationEnabled,
      portalActive,
      markPortalActive,
      handleExitComplete,
    ]
  );

  return (
    <MorphingDialogContext.Provider value={contextValue}>
      {transition ? (
        <MotionConfig transition={transition}>{children}</MotionConfig>
      ) : (
        children
      )}
    </MorphingDialogContext.Provider>
  );
}

export type MorphingDialogProps = {
  children: React.ReactNode;
  transition?: Transition;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  onExitComplete?: () => void;
  disableLayoutAnimation?: boolean;
  returnFocusRef?: React.RefObject<HTMLElement | null>;
};

function MorphingDialog({
  children,
  transition,
  open,
  onOpenChange,
  onExitComplete,
  disableLayoutAnimation,
  returnFocusRef,
}: MorphingDialogProps) {
  return (
    <MorphingDialogProvider
      transition={transition}
      open={open}
      onOpenChange={onOpenChange}
      onExitComplete={onExitComplete}
      disableLayoutAnimation={disableLayoutAnimation}
      returnFocusRef={returnFocusRef}
    >
      {children}
    </MorphingDialogProvider>
  );
}

export type MorphingDialogTriggerProps = {
  children: React.ReactNode;
  className?: string;
  style?: React.CSSProperties;
  triggerRef?: React.RefObject<HTMLDivElement>;
  onClick?: (event: React.MouseEvent<HTMLDivElement>) => void;
  'aria-label'?: string;
};

function MorphingDialogTrigger({
  children,
  className,
  style,
  triggerRef: triggerRefProp,
  onClick,
  'aria-label': ariaLabel,
}: MorphingDialogTriggerProps) {
  const { setIsOpen, isOpen, uniqueId, triggerRef, layoutAnimationEnabled } =
    useMorphingDialog();

  const handleClick = useCallback(
    (event: React.MouseEvent<HTMLDivElement>) => {
      onClick?.(event);
      if (event.defaultPrevented) return;
      setIsOpen(!isOpen);
    },
    [isOpen, setIsOpen, onClick]
  );

  const handleKeyDown = useCallback(
    (event: React.KeyboardEvent<HTMLDivElement>) => {
      if (event.key === 'Enter' || event.key === ' ') {
        event.preventDefault();
        setIsOpen(!isOpen);
      }
    },
    [isOpen, setIsOpen]
  );

  // 移动端/禁用布局动画场景下，渲染轻量原生 div，避免虚拟列表滚动时反复注册全局 layoutId 投影树导致卡顿
  if (!layoutAnimationEnabled) {
    return (
      <div
        ref={triggerRefProp ?? triggerRef}
        className={cn('relative cursor-pointer', className)}
        onClick={handleClick}
        onKeyDown={handleKeyDown}
        style={style}
        aria-haspopup='dialog'
        aria-expanded={isOpen}
        aria-controls={`motion-ui-morphing-dialog-content-${uniqueId}`}
        aria-label={ariaLabel ?? `Open dialog ${uniqueId}`}
        role='button'
        tabIndex={0}
      >
        {children}
      </div>
    );
  }

  // Important: when dialog is open, framer-motion shared-layout can temporarily
  // "flash" the trigger back into its original position during internal re-layouts.
  // To make this robust, we render a non-motion placeholder (still in layout flow)
  // instead of the motion trigger while open.
  if (isOpen) {
    return (
      <div
        ref={triggerRefProp ?? triggerRef}
        className={cn('relative', className)}
        style={{ ...style, visibility: 'hidden', pointerEvents: 'none' }}
        aria-hidden
      >
        {children}
      </div>
    );
  }

  return (
    <motion.div
      ref={triggerRefProp ?? triggerRef}
      layoutId={`dialog-${uniqueId}`}
      className={cn('relative cursor-pointer', className)}
      onClick={handleClick}
      onKeyDown={handleKeyDown}
      style={style}
      aria-haspopup='dialog'
      aria-expanded={isOpen}
      aria-controls={`motion-ui-morphing-dialog-content-${uniqueId}`}
      aria-label={ariaLabel ?? `Open dialog ${uniqueId}`}
      role='button'
      tabIndex={0}
    >
      {children}
    </motion.div>
  );
}

export type MorphingDialogContentProps = {
  children: React.ReactNode;
  className?: string;
  style?: React.CSSProperties;
};

function MorphingDialogContent({
  children,
  className,
  style,
}: MorphingDialogContentProps) {
  const {
    setIsOpen,
    isOpen,
    uniqueId,
    triggerRef,
    returnFocusRef,
    layoutAnimationEnabled,
    markPortalActive,
  } = useMorphingDialog();
  const containerRef = useRef<HTMLDivElement>(null!);
  const firstFocusableElementRef = useRef<HTMLElement | null>(null);
  const lastFocusableElementRef = useRef<HTMLElement | null>(null);

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented) return;
      if (event.key === 'Escape') {
        // 与下方 useClickOutside 的忽略逻辑一致：上层 portal 内容（Select/浮层等）
        // 打开时 Escape 只关闭上层，不连带关闭本对话框
        for (const slot of PORTAL_IGNORED_SLOTS) {
          if (document.querySelector(`[data-slot="${slot}"]`)) return;
        }
        setIsOpen(false);
      }
      if (event.key === 'Tab') {
        if (!firstFocusableElementRef.current || !lastFocusableElementRef.current) return;

        if (event.shiftKey) {
          if (document.activeElement === firstFocusableElementRef.current) {
            event.preventDefault();
            lastFocusableElementRef.current.focus();
          }
        } else {
          if (document.activeElement === lastFocusableElementRef.current) {
            event.preventDefault();
            firstFocusableElementRef.current.focus();
          }
        }
      }
    };

    document.addEventListener('keydown', handleKeyDown);

    return () => {
      document.removeEventListener('keydown', handleKeyDown);
    };
  }, [setIsOpen]);

  useEffect(() => {
    if (!isOpen) return;

    const focusReturnTarget = returnFocusRef?.current ?? triggerRef.current;
    lockBodyScroll();
    // Defer focusable-elements scan + focus() to next frame so the open
    // animation can start on the same frame without triggering forced reflow.
    const rafId = window.requestAnimationFrame(() => {
      markPortalActive();
      const root = containerRef.current;
      if (!root) return;
      const focusableElements = root.querySelectorAll(
        'button, [href], input, select, textarea, [tabindex]:not([tabindex="-1"])'
      );
      if (focusableElements && focusableElements.length > 0) {
        firstFocusableElementRef.current = focusableElements[0] as HTMLElement;
        lastFocusableElementRef.current = focusableElements[focusableElements.length - 1] as HTMLElement;
        (focusableElements[0] as HTMLElement).focus();
      }
    });

    return () => {
      window.cancelAnimationFrame(rafId);
      unlockBodyScroll();
      if (focusReturnTarget?.isConnected) {
        focusReturnTarget.focus();
      }
    };
  }, [isOpen, triggerRef, returnFocusRef, markPortalActive]);

  useClickOutside(
    containerRef,
    () => {
      if (isOpen) {
        setIsOpen(false);
      }
    },
    (event) => {
      const target = event.target as HTMLElement | null;
      for (const slot of PORTAL_IGNORED_SLOTS) {
        const selector = `[data-slot="${slot}"]`;
        if (target?.closest(selector)) return true;
        if (document.querySelector(selector)) return true;
      }
      return false;
    }
  );

  if (!layoutAnimationEnabled) {
    return (
      <motion.div
        ref={containerRef}
        id={`motion-ui-morphing-dialog-content-${uniqueId}`}
        initial={{ opacity: 0, scale: 0.96, y: 18 }}
        animate={{ opacity: 1, scale: 1, y: 0, transition: SPRING.sheet }}
        exit={{
          opacity: 0,
          scale: 0.97,
          y: 10,
          transition: { duration: 0.16, ease: [0.4, 0, 1, 1] },
        }}
        className={cn('overflow-hidden', className)}
        style={style}
        role='dialog'
        aria-modal='true'
        aria-labelledby={`motion-ui-morphing-dialog-title-${uniqueId}`}
        aria-describedby={`motion-ui-morphing-dialog-description-${uniqueId}`}
      >
        {children}
      </motion.div>
    );
  }

  return (
    <motion.div
      ref={containerRef}
      id={`motion-ui-morphing-dialog-content-${uniqueId}`}
      layoutId={`dialog-${uniqueId}`}
      className={cn('overflow-hidden', className)}
      style={style}
      role='dialog'
      aria-modal='true'
      aria-labelledby={`motion-ui-morphing-dialog-title-${uniqueId}`}
      aria-describedby={`motion-ui-morphing-dialog-description-${uniqueId}`}
    >
      {children}
    </motion.div>
  );
}

export type MorphingDialogContainerProps = {
  children: React.ReactNode;
  className?: string;
  style?: React.CSSProperties;
};

function MorphingDialogContainer({ children }: MorphingDialogContainerProps) {
  const {
    isOpen,
    uniqueId,
    portalActive,
    handleExitComplete,
    layoutAnimationEnabled,
  } = useMorphingDialog();

  // 懒挂载 Portal：未打开的卡片不再通过 setTimeout(0) 二次渲染并创建空的 document.body Portal
  if ((!isOpen && !portalActive) || typeof document === 'undefined') {
    return null;
  }

  return createPortal(
    <AnimatePresence
      initial={!layoutAnimationEnabled}
      mode='sync'
      onExitComplete={handleExitComplete}
    >
      {isOpen && (
        <>
          <motion.div
            key={`backdrop-${uniqueId}`}
            className='fixed inset-0 h-full w-full bg-black/45 md:bg-white/40 md:backdrop-blur-xs md:dark:bg-black/40 z-50'
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            exit={{ opacity: 0 }}
            transition={{ duration: 0.16 }}
          />
          <div className='fixed inset-0 z-50 flex items-center justify-center'>
            {children}
          </div>
        </>
      )}
    </AnimatePresence>,
    document.body
  );
}

export type MorphingDialogTitleProps = {
  children: React.ReactNode;
  className?: string;
  style?: React.CSSProperties;
};

function MorphingDialogTitle({
  children,
  className,
  style,
}: MorphingDialogTitleProps) {
  const { uniqueId, layoutAnimationEnabled } = useMorphingDialog();

  if (!layoutAnimationEnabled) {
    return (
      <div
        id={`motion-ui-morphing-dialog-title-${uniqueId}`}
        className={className}
        style={style}
      >
        {children}
      </div>
    );
  }

  return (
    <motion.div
      id={`motion-ui-morphing-dialog-title-${uniqueId}`}
      layoutId={`dialog-title-container-${uniqueId}`}
      className={className}
      style={style}
      layout
    >
      {children}
    </motion.div>
  );
}

export type MorphingDialogSubtitleProps = {
  children: React.ReactNode;
  className?: string;
  style?: React.CSSProperties;
};

function MorphingDialogSubtitle({
  children,
  className,
  style,
}: MorphingDialogSubtitleProps) {
  const { uniqueId, layoutAnimationEnabled } = useMorphingDialog();

  if (!layoutAnimationEnabled) {
    return (
      <div className={className} style={style}>
        {children}
      </div>
    );
  }

  return (
    <motion.div
      layoutId={`dialog-subtitle-container-${uniqueId}`}
      className={className}
      style={style}
    >
      {children}
    </motion.div>
  );
}

export type MorphingDialogDescriptionProps = {
  children: React.ReactNode;
  className?: string;
  disableLayoutAnimation?: boolean;
  variants?: {
    initial: Variant;
    animate: Variant;
    exit: Variant;
  };
};

function MorphingDialogDescription({
  children,
  className,
  variants,
  disableLayoutAnimation,
}: MorphingDialogDescriptionProps) {
  const { uniqueId, layoutAnimationEnabled } = useMorphingDialog();

  if (!layoutAnimationEnabled && !variants) {
    return (
      <div
        className={className}
        id={`motion-ui-morphing-dialog-description-${uniqueId}`}
      >
        {children}
      </div>
    );
  }

  return (
    <motion.div
      key={`dialog-description-${uniqueId}`}
      layoutId={
        disableLayoutAnimation || !layoutAnimationEnabled
          ? undefined
          : `dialog-description-content-${uniqueId}`
      }
      variants={variants}
      className={className}
      initial='initial'
      animate='animate'
      exit='exit'
      id={`motion-ui-morphing-dialog-description-${uniqueId}`}
    >
      {children}
    </motion.div>
  );
}

export type MorphingDialogImageProps = {
  src: string;
  alt: string;
  className?: string;
  style?: React.CSSProperties;
};

function MorphingDialogImage({
  src,
  alt,
  className,
  style,
}: MorphingDialogImageProps) {
  const { uniqueId, layoutAnimationEnabled } = useMorphingDialog();

  return (
    <motion.img
      src={src}
      alt={alt}
      className={cn(className)}
      layoutId={layoutAnimationEnabled ? `dialog-img-${uniqueId}` : undefined}
      style={style}
    />
  );
}

export type MorphingDialogCloseProps = {
  children?: React.ReactNode;
  className?: string;
  variants?: {
    initial: Variant;
    animate: Variant;
    exit: Variant;
  };
};

function MorphingDialogClose({
  children,
  className,
  variants,
}: MorphingDialogCloseProps) {
  const { setIsOpen, uniqueId } = useMorphingDialog();

  const handleClose = useCallback(() => {
    setIsOpen(false);
  }, [setIsOpen]);

  return (
    <motion.button
      onClick={handleClose}
      type='button'
      aria-label='Close dialog'
      key={`dialog-close-${uniqueId}`}
      className={cn('absolute top-6 right-6', className)}
      initial='initial'
      animate='animate'
      exit='exit'
      variants={variants}
    >
      {children || <XIcon size={24} />}
    </motion.button>
  );
}

export {
  MorphingDialog,
  MorphingDialogTrigger,
  MorphingDialogContainer,
  MorphingDialogContent,
  MorphingDialogClose,
  MorphingDialogTitle,
  MorphingDialogSubtitle,
  MorphingDialogDescription,
  MorphingDialogImage,
  useMorphingDialog,
};
