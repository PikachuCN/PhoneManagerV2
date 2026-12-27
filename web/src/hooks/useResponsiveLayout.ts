import { useEffect, useState } from 'react';

export interface ResponsiveLayoutState {
  viewportWidth: number;
  viewportHeight: number;
  isCompactDesktop: boolean;
  unpinTableFixed: boolean;
  isNarrowScreen: boolean;
  isShortViewport: boolean;
}

const DEFAULT_WIDTH = 1440;
const DEFAULT_HEIGHT = 900;

export function buildResponsiveLayoutState(
  viewportWidth: number,
  viewportHeight: number,
): ResponsiveLayoutState {
  return {
    viewportWidth,
    viewportHeight,
    isCompactDesktop: viewportWidth < 1280,
    unpinTableFixed: viewportWidth < 1200,
    isNarrowScreen: viewportWidth < 960,
    isShortViewport: viewportHeight <= 760,
  };
}

function readViewportSize(): { width: number; height: number } {
  if (typeof window === 'undefined') {
    return { width: DEFAULT_WIDTH, height: DEFAULT_HEIGHT };
  }
  return {
    width: window.innerWidth || DEFAULT_WIDTH,
    height: window.innerHeight || DEFAULT_HEIGHT,
  };
}

export function useResponsiveLayout(): ResponsiveLayoutState {
  const [state, setState] = useState<ResponsiveLayoutState>(() => {
    const { width, height } = readViewportSize();
    return buildResponsiveLayoutState(width, height);
  });

  useEffect(() => {
    if (typeof window === 'undefined') {
      return undefined;
    }

    let rafId: number | null = null;

    const syncSize = () => {
      rafId = null;
      const { width, height } = readViewportSize();
      setState((prev) => {
        if (prev.viewportWidth === width && prev.viewportHeight === height) {
          return prev;
        }
        return buildResponsiveLayoutState(width, height);
      });
    };

    const scheduleSync = () => {
      if (rafId !== null) {
        return;
      }
      if (typeof window.requestAnimationFrame === 'function') {
        rafId = window.requestAnimationFrame(syncSize);
      } else {
        syncSize();
      }
    };

    syncSize();
    window.addEventListener('resize', scheduleSync, { passive: true });
    window.addEventListener('orientationchange', scheduleSync, { passive: true });

    return () => {
      window.removeEventListener('resize', scheduleSync);
      window.removeEventListener('orientationchange', scheduleSync);
      if (rafId !== null && typeof window.cancelAnimationFrame === 'function') {
        window.cancelAnimationFrame(rafId);
      }
    };
  }, []);

  return state;
}

export default useResponsiveLayout;
