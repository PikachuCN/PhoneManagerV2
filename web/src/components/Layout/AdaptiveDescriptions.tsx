import { Descriptions } from 'antd';
import type { DescriptionsProps } from 'antd';
import React, { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';

export interface AdaptiveDescriptionsProps extends Omit<DescriptionsProps, 'column'> {
  maxColumns?: number;
  twoColMinWidth?: number;
  threeColMinWidth?: number;
}

type DescriptionsItemSpan = NonNullable<DescriptionsProps['items']>[number]['span'];

type AdaptiveDescriptionsComponent = React.FC<AdaptiveDescriptionsProps> & {
  Item: typeof Descriptions.Item;
};

const useIsomorphicLayoutEffect =
  typeof window !== 'undefined' ? useLayoutEffect : useEffect;

function resolveColumns(
  width: number,
  maxColumns: number,
  twoColMinWidth: number,
  threeColMinWidth: number,
): number {
  const safeMax = Math.max(1, Math.floor(maxColumns));
  if (width < twoColMinWidth) {
    return 1;
  }
  if (width < threeColMinWidth) {
    return Math.min(2, safeMax);
  }
  return Math.min(3, safeMax);
}

function clampSpan(
  span: DescriptionsItemSpan,
  effectiveColumns: number,
): DescriptionsItemSpan {
  if (span === undefined || span === 'filled') {
    return span;
  }
  if (typeof span === 'number') {
    return Math.max(1, Math.min(span, effectiveColumns));
  }
  if (typeof span === 'object' && span !== null) {
    const clamped: Record<string, number | undefined> = {};
    for (const [bp, val] of Object.entries(span)) {
      clamped[bp] =
        typeof val === 'number' ? Math.max(1, Math.min(val, effectiveColumns)) : val;
    }
    return clamped as DescriptionsItemSpan;
  }
  return span;
}

function normalizeChildren(
  nodes: React.ReactNode,
  effectiveColumns: number,
): React.ReactNode {
  return React.Children.map(nodes, (child) => {
    if (!React.isValidElement(child)) {
      return child;
    }

    if (child.type === React.Fragment) {
      const fragmentProps = child.props as { children?: React.ReactNode };
      return React.cloneElement(
        child as React.ReactElement<{ children?: React.ReactNode }>,
        undefined,
        normalizeChildren(fragmentProps.children, effectiveColumns),
      );
    }

    const itemProps = child.props as { span?: DescriptionsItemSpan };
    const isDescriptionsItem =
      child.type === Descriptions.Item || itemProps.span !== undefined;

    if (!isDescriptionsItem || itemProps.span === undefined || itemProps.span === 'filled') {
      return child;
    }

    const nextSpan = clampSpan(itemProps.span, effectiveColumns);
    if (nextSpan === itemProps.span) {
      return child;
    }

    return React.cloneElement(
      child as React.ReactElement<{ span?: DescriptionsItemSpan }>,
      { span: nextSpan },
    );
  });
}

const AdaptiveDescriptionsBase: React.FC<AdaptiveDescriptionsProps> = ({
  maxColumns = 3,
  twoColMinWidth = 520,
  threeColMinWidth = 940,
  className,
  items,
  children,
  ...restProps
}) => {
  const safeMax = Math.max(1, Math.floor(maxColumns));
  const wrapRef = useRef<HTMLDivElement | null>(null);
  // 初始默认 2 列（受 safeMax 限制），避免首帧 3 列闪烁挤压
  const [columns, setColumns] = useState<number>(() => Math.min(2, safeMax));
  const [isNarrow, setIsNarrow] = useState<boolean>(false);

  useIsomorphicLayoutEffect(() => {
    const el = wrapRef.current;
    if (!el) return;

    const updateByWidth = (width: number) => {
      if (width <= 0) return;
      const nextCols = resolveColumns(width, safeMax, twoColMinWidth, threeColMinWidth);
      setColumns((prev) => (prev === nextCols ? prev : nextCols));
      const narrow = width < 520;
      setIsNarrow((prev) => (prev === narrow ? prev : narrow));
    };

    updateByWidth(el.getBoundingClientRect().width);

    if (typeof ResizeObserver !== 'undefined') {
      const observer = new ResizeObserver((entries) => {
        const entry = entries[0];
        const width = entry ? entry.contentRect.width : el.getBoundingClientRect().width;
        updateByWidth(width);
      });
      observer.observe(el);
      return () => observer.disconnect();
    }

    const handleResize = () => updateByWidth(el.getBoundingClientRect().width);
    window.addEventListener('resize', handleResize);
    return () => window.removeEventListener('resize', handleResize);
  }, [safeMax, twoColMinWidth, threeColMinWidth]);

  const effectiveColumns = Math.max(1, Math.min(columns, safeMax));

  const normalizedItems = useMemo(() => {
    if (!items) return undefined;
    return items.map((item) => {
      if (!item || item.span === undefined || item.span === 'filled') {
        return item;
      }
      const nextSpan = clampSpan(item.span, effectiveColumns);
      if (nextSpan === item.span) {
        return item;
      }
      return { ...item, span: nextSpan };
    });
  }, [items, effectiveColumns]);

  const normalizedChildren = useMemo(() => {
    if (children === undefined || children === null) {
      return children;
    }
    return normalizeChildren(children, effectiveColumns);
  }, [children, effectiveColumns]);

  const mergedClassName = ['pm-adaptive-descriptions', className].filter(Boolean).join(' ');

  return (
    <div
      ref={wrapRef}
      className="pm-adaptive-descriptions-wrap"
      data-narrow={isNarrow ? 'true' : undefined}
    >
      <Descriptions
        {...restProps}
        column={effectiveColumns}
        className={mergedClassName}
        items={normalizedItems}
      >
        {normalizedChildren}
      </Descriptions>
    </div>
  );
};

const AdaptiveDescriptions = AdaptiveDescriptionsBase as AdaptiveDescriptionsComponent;
AdaptiveDescriptions.Item = Descriptions.Item;

export default AdaptiveDescriptions;
