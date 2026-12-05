"use client"
import * as React from "react"

const MOBILE_BREAKPOINT = 768

function createMediaQueryStore(query: string) {
  let mediaQueryList: MediaQueryList | null = null
  const listeners = new Set<() => void>()

  const notify = () => {
    listeners.forEach((listener) => listener())
  }

  const getMediaQueryList = () => {
    if (typeof window === "undefined") return null
    if (!mediaQueryList) {
      mediaQueryList = window.matchMedia(query)
    }
    return mediaQueryList
  }

  return {
    subscribe(listener: () => void) {
      const mql = getMediaQueryList()
      if (!mql) return () => {}
      if (listeners.size === 0) {
        mql.addEventListener("change", notify)
      }
      listeners.add(listener)
      return () => {
        listeners.delete(listener)
        if (listeners.size === 0) {
          mql.removeEventListener("change", notify)
        }
      }
    },
    getSnapshot() {
      return getMediaQueryList()?.matches ?? false
    },
    getServerSnapshot() {
      return false
    },
  }
}

const mobileMediaStore = createMediaQueryStore(`(max-width: ${MOBILE_BREAKPOINT - 0.02}px)`)
const coarseOrSmallMediaStore = createMediaQueryStore(
  `(max-width: ${MOBILE_BREAKPOINT - 0.02}px), (pointer: coarse)`
)

export function useIsMobile() {
  return React.useSyncExternalStore(
    mobileMediaStore.subscribe,
    mobileMediaStore.getSnapshot,
    mobileMediaStore.getServerSnapshot
  )
}

export function useIsCoarseOrSmallScreen() {
  return React.useSyncExternalStore(
    coarseOrSmallMediaStore.subscribe,
    coarseOrSmallMediaStore.getSnapshot,
    coarseOrSmallMediaStore.getServerSnapshot
  )
}
