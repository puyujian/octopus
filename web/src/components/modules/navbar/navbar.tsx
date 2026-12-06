"use client"

import { motion } from "motion/react"
import { useTranslations } from "next-intl"
import { cn } from "@/lib/utils"
import { useNavStore, type NavItem } from "@/components/modules/navbar"
import { ROUTES } from "@/route/config"
import { usePreload } from "@/route/use-preload"
import { EASING, ENTRANCE_VARIANTS, SPRING } from "@/lib/animations/fluid-transitions"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/animate-ui/components/animate/tooltip"
import { useIsMobile } from "@/hooks/use-mobile"

export function NavBar() {
    const activeItem = useNavStore((state) => state.activeItem)
    const setActiveItem = useNavStore((state) => state.setActiveItem)
    const { preload } = usePreload()
    const t = useTranslations("navbar")
    const isMobile = useIsMobile()

    return (
        <div className="relative md:z-40 md:min-h-screen">
            <motion.nav
                aria-label="Main Navigation"
                className={cn(
                    "fixed inset-x-0 bottom-0 z-40 grid grid-cols-7 items-center gap-0.5",
                    "border-t border-sidebar-border/80 bg-sidebar/95 text-sidebar-foreground backdrop-blur-md",
                    "pt-1.5 pb-[max(0.375rem,env(safe-area-inset-bottom))] pl-[max(0.25rem,env(safe-area-inset-left))] pr-[max(0.25rem,env(safe-area-inset-right))]",
                    "shadow-[0_-4px_16px_rgba(0,0,0,0.06)]",
                    "md:sticky md:top-30 md:inset-x-auto md:bottom-auto md:z-auto md:flex md:flex-col md:items-center md:gap-3",
                    "md:rounded-3xl md:border md:border-sidebar-border md:bg-sidebar md:backdrop-blur-none",
                    "md:pt-3 md:pb-3 md:pl-3 md:pr-3 md:shadow-sm"
                )}
                variants={isMobile ? undefined : ENTRANCE_VARIANTS.navbar}
                initial={isMobile ? { opacity: 0, y: 14 } : "initial"}
                animate={isMobile ? { opacity: 1, y: 0 } : "animate"}
                transition={isMobile ? { duration: 0.26, ease: EASING.easeOutExpo } : undefined}
            >
                {ROUTES.map((route, index) => {
                    const isActive = activeItem === route.id
                    const label = t(route.id)
                    return (
                        <Tooltip key={route.id} side="right" sideOffset={12}>
                            <TooltipTrigger asChild>
                                <motion.button
                                    type="button"
                                    aria-label={label}
                                    aria-current={isActive ? "page" : undefined}
                                    onClick={() => setActiveItem(route.id as NavItem)}
                                    onMouseEnter={() => preload(route.id)}
                                    onTouchStart={() => preload(route.id)}
                                    onFocus={() => preload(route.id)}
                                    className={cn(
                                        "relative z-20 flex min-h-[46px] min-w-0 flex-col items-center justify-center gap-0.5 rounded-xl px-0.5 py-1 transition-colors",
                                        "md:min-h-0 md:rounded-2xl md:p-3",
                                        isActive
                                            ? "text-sidebar-primary-foreground"
                                            : "text-sidebar-foreground/65 hover:bg-sidebar-accent/60 md:text-sidebar-foreground/60 md:hover:bg-sidebar-accent"
                                    )}
                                    initial={isMobile ? false : { opacity: 0, scale: 0.8 }}
                                    animate={{
                                        opacity: 1,
                                        scale: 1,
                                        transition: isMobile
                                            ? { duration: 0 }
                                            : {
                                                delay: index * 0.04,
                                                duration: 0.25,
                                            },
                                    }}
                                    whileHover={isMobile ? undefined : { scale: 1.1, zIndex: 30 }}
                                    whileTap={{ scale: 0.92 }}
                                >
                                    {isActive && (
                                        <motion.div
                                            layoutId="navbar-indicator"
                                            className="absolute inset-0 rounded-xl bg-sidebar-primary/90 shadow-xs md:rounded-2xl md:bg-sidebar-primary md:shadow-none z-0"
                                            transition={SPRING.snappy}
                                        />
                                    )}
                                    <motion.span
                                        animate={isActive ? { scale: [1, 1.14, 1], y: [0, -1.5, 0] } : { scale: 1, y: 0 }}
                                        transition={{ duration: 0.28, ease: EASING.easeOutExpo }}
                                        className="relative z-10 flex items-center justify-center"
                                    >
                                        <route.icon className="size-[18px] md:size-6" strokeWidth={2} />
                                    </motion.span>
                                    <span className="relative z-10 max-w-full truncate text-[10px] leading-tight font-medium md:hidden">
                                        {label}
                                    </span>
                                </motion.button>
                            </TooltipTrigger>
                            <TooltipContent>{label}</TooltipContent>
                        </Tooltip>
                    )
                })}
            </motion.nav>
        </div>
    )
}
