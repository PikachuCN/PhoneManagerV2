import type React from 'react';
import { useCallback, useEffect, useRef, useState } from 'react';

interface VendorFullscreenDocument extends Document {
  webkitFullscreenElement?: Element | null;
  webkitExitFullscreen?: () => Promise<void> | void;
  webkitFullscreenEnabled?: boolean;
}

interface VendorFullscreenElement extends HTMLElement {
  webkitRequestFullscreen?: () => Promise<void> | void;
}

export interface StageFullscreenState {
  /** 是否处于全屏态（原生 Fullscreen API 或 CSS 视口全屏兜底） */
  isFullscreen: boolean;
  /** 是否当前正在使用 CSS 视口全屏兜底模式 */
  isCssFullscreen: boolean;
  /** 进入全屏（优先原生 Fullscreen API，受限时自动无缝降级 CSS 视口全屏） */
  enterFullscreen: () => Promise<void>;
  /** 退出全屏 */
  exitFullscreen: () => Promise<void>;
  /** 切换全屏 */
  toggleFullscreen: () => Promise<void>;
  /** 为全屏顶层浮层提供容器，防止 Ant Design Tooltip/Popover 被原生 Top Layer 遮挡 */
  getPopupContainer: (triggerNode?: HTMLElement) => HTMLElement;
}

function getActiveFullscreenElement(): Element | null {
  if (typeof document === 'undefined') {
    return null;
  }
  const doc = document as VendorFullscreenDocument;
  return doc.fullscreenElement ?? doc.webkitFullscreenElement ?? null;
}

/**
 * 投屏舞台全屏管理 Hook：
 * - 优先使用浏览器原生 Fullscreen API（兼容 webkit 前缀）并监听 fullscreenchange 精准同步原生 Esc 退出；
 * - 若运行在受限 WebView / iframe 或请求被拒，自动无缝降级为 CSS 视口全屏（100vw × 100dvh），
 *   锁定 body 滚动并在退出/卸载时可靠恢复，同时监听全局 Escape 按键退出。
 */
export function useStageFullscreen(
  containerRef: React.RefObject<HTMLElement | null>,
): StageFullscreenState {
  const [isNativeFullscreen, setIsNativeFullscreen] = useState(false);
  const [isCssFullscreen, setIsCssFullscreen] = useState(false);

  const savedBodyOverflowRef = useRef<string | null>(null);
  const activeContainerRef = useRef<HTMLElement | null>(null);

  const isFullscreen = isNativeFullscreen || isCssFullscreen;

  // 监听浏览器原生 fullscreenchange / webkitfullscreenchange，确保按原生 Esc 时状态精准同步
  useEffect(() => {
    if (typeof document === 'undefined') {
      return undefined;
    }

    const syncNativeState = () => {
      const container = containerRef.current;
      const activeEl = getActiveFullscreenElement();
      const matched = Boolean(container && activeEl === container);
      setIsNativeFullscreen(matched);
      if (matched) {
        activeContainerRef.current = container;
        setIsCssFullscreen(false);
      } else if (activeContainerRef.current === container) {
        activeContainerRef.current = null;
      }
    };

    syncNativeState();
    document.addEventListener('fullscreenchange', syncNativeState);
    document.addEventListener('webkitfullscreenchange', syncNativeState);

    return () => {
      document.removeEventListener('fullscreenchange', syncNativeState);
      document.removeEventListener('webkitfullscreenchange', syncNativeState);
    };
  }, [containerRef]);

  // CSS 视口全屏兜底态：锁定背景滚动、监听全局 Escape 退出，并在退出及卸载时可靠恢复 body.style.overflow
  useEffect(() => {
    if (typeof document === 'undefined' || !isCssFullscreen) {
      return undefined;
    }

    savedBodyOverflowRef.current = document.body.style.overflow;
    document.body.style.overflow = 'hidden';

    const handleGlobalKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        e.stopPropagation();
        setIsCssFullscreen(false);
      }
    };

    window.addEventListener('keydown', handleGlobalKeyDown, true);

    return () => {
      window.removeEventListener('keydown', handleGlobalKeyDown, true);
      if (savedBodyOverflowRef.current !== null) {
        document.body.style.overflow = savedBodyOverflowRef.current;
        savedBodyOverflowRef.current = null;
      }
    };
  }, [isCssFullscreen]);

  // 组件卸载时若仍占用原生全屏，主动安全退出
  useEffect(() => {
    return () => {
      if (typeof document === 'undefined') {
        return;
      }
      const tracked = activeContainerRef.current ?? containerRef.current;
      if (tracked && getActiveFullscreenElement() === tracked) {
        const doc = document as VendorFullscreenDocument;
        try {
          if (typeof doc.exitFullscreen === 'function') {
            void Promise.resolve(doc.exitFullscreen()).catch(() => {});
          } else if (typeof doc.webkitExitFullscreen === 'function') {
            void Promise.resolve(doc.webkitExitFullscreen()).catch(() => {});
          }
        } catch {
          // ignore unmount cleanup failure
        }
      }
    };
  }, [containerRef]);

  const enterFullscreen = useCallback(async () => {
    const el = containerRef.current as VendorFullscreenElement | null;
    if (!el) {
      return;
    }

    if (getActiveFullscreenElement() === el) {
      activeContainerRef.current = el;
      setIsNativeFullscreen(true);
      setIsCssFullscreen(false);
      return;
    }

    const doc = typeof document !== 'undefined' ? (document as VendorFullscreenDocument) : null;
    const canStandard =
      doc !== null &&
      typeof el.requestFullscreen === 'function' &&
      doc.fullscreenEnabled !== false;
    const canWebkit =
      doc !== null &&
      typeof el.webkitRequestFullscreen === 'function' &&
      doc.webkitFullscreenEnabled !== false;

    if (canStandard || canWebkit) {
      try {
        if (canStandard && el.requestFullscreen) {
          await el.requestFullscreen();
        } else if (canWebkit && el.webkitRequestFullscreen) {
          await Promise.resolve(el.webkitRequestFullscreen());
        }

        if (getActiveFullscreenElement() === el) {
          activeContainerRef.current = el;
          setIsNativeFullscreen(true);
          setIsCssFullscreen(false);
          return;
        }
      } catch {
        // 受限 WebView / iframe 或策略拒绝时无缝降级至 CSS 视口全屏
      }
    }

    setIsNativeFullscreen(false);
    setIsCssFullscreen(true);
  }, [containerRef]);

  const exitFullscreen = useCallback(async () => {
    setIsCssFullscreen(false);

    if (typeof document === 'undefined') {
      setIsNativeFullscreen(false);
      return;
    }

    const el = containerRef.current ?? activeContainerRef.current;
    const activeEl = getActiveFullscreenElement();
    if (el && activeEl === el) {
      const doc = document as VendorFullscreenDocument;
      try {
        if (typeof doc.exitFullscreen === 'function') {
          await doc.exitFullscreen();
        } else if (typeof doc.webkitExitFullscreen === 'function') {
          await Promise.resolve(doc.webkitExitFullscreen());
        }
      } catch {
        // ignore exit errors
      } finally {
        const stillNative = Boolean(el && getActiveFullscreenElement() === el);
        setIsNativeFullscreen(stillNative);
        if (!stillNative) {
          activeContainerRef.current = null;
        }
      }
    } else {
      activeContainerRef.current = null;
      setIsNativeFullscreen(false);
    }
  }, [containerRef]);

  const toggleFullscreen = useCallback(async () => {
    if (isNativeFullscreen || isCssFullscreen) {
      await exitFullscreen();
    } else {
      await enterFullscreen();
    }
  }, [isNativeFullscreen, isCssFullscreen, enterFullscreen, exitFullscreen]);

  const getPopupContainer = useCallback(
    (_triggerNode?: HTMLElement): HTMLElement => {
      if (isFullscreen && containerRef.current) {
        return containerRef.current;
      }
      return document.body;
    },
    [isFullscreen, containerRef],
  );

  return {
    isFullscreen,
    isCssFullscreen,
    enterFullscreen,
    exitFullscreen,
    toggleFullscreen,
    getPopupContainer,
  };
}

export default useStageFullscreen;
