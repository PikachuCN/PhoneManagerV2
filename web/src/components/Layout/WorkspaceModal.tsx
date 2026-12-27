import { FullscreenExitOutlined, FullscreenOutlined } from '@ant-design/icons';
import { ModalForm } from '@ant-design/pro-components';
import type { ModalFormProps } from '@ant-design/pro-components';
import { Button, Modal, Tooltip } from 'antd';
import type { ModalProps } from 'antd';
import React, { useCallback, useEffect, useMemo, useState } from 'react';

export interface WorkspaceModalProps extends Omit<ModalProps, 'width' | 'title'> {
  title?: React.ReactNode;
  subtitle?: React.ReactNode;
  headerExtra?: React.ReactNode;
  defaultWidth?: string | number;
  defaultFullscreen?: boolean;
  allowFullscreen?: boolean;
  bodyClassName?: string;
  bodyStyle?: React.CSSProperties;
  onFullscreenChange?: (fullscreen: boolean) => void;
}

export interface WorkspaceModalFormProps<
  T = Record<string, any>,
  U = Record<string, any>,
> extends ModalFormProps<T, U> {
  defaultWidth?: string | number;
  defaultFullscreen?: boolean;
  allowFullscreen?: boolean;
  subtitle?: React.ReactNode;
  headerExtra?: React.ReactNode;
  bodyClassName?: string;
  bodyStyle?: React.CSSProperties;
  onFullscreenChange?: (fullscreen: boolean) => void;
}

function renderWorkspaceHeader(params: {
  title?: React.ReactNode;
  subtitle?: React.ReactNode;
  headerExtra?: React.ReactNode;
  allowFullscreen: boolean;
  fullscreen: boolean;
  onToggleFullscreen: () => void;
}): React.ReactNode {
  const { title, subtitle, headerExtra, allowFullscreen, fullscreen, onToggleFullscreen } = params;
  if (title == null && subtitle == null && headerExtra == null && !allowFullscreen) {
    return undefined;
  }

  return (
    <div className="pm-workspace-modal-header-inner">
      <div className="pm-workspace-modal-title-group">
        {title != null && <div className="pm-workspace-modal-title">{title}</div>}
        {subtitle != null && <div className="pm-workspace-modal-subtitle">{subtitle}</div>}
      </div>
      {(headerExtra != null || allowFullscreen) && (
        <div className="pm-workspace-modal-actions">
          {headerExtra}
          {allowFullscreen && (
            <Tooltip title={fullscreen ? '退出全屏' : '全屏显示'}>
              <Button
                size="small"
                className="pm-workspace-modal-fs-btn"
                aria-label={fullscreen ? '退出全屏' : '全屏显示'}
                icon={fullscreen ? <FullscreenExitOutlined /> : <FullscreenOutlined />}
                onClick={onToggleFullscreen}
              />
            </Tooltip>
          )}
        </div>
      )}
    </div>
  );
}

const WorkspaceModal: React.FC<WorkspaceModalProps> = ({
  title,
  subtitle,
  headerExtra,
  defaultWidth = 'min(1280px, 94vw)',
  defaultFullscreen = false,
  allowFullscreen = true,
  bodyClassName,
  bodyStyle,
  onFullscreenChange,
  open,
  centered = true,
  destroyOnClose = true,
  className,
  wrapClassName,
  classNames,
  styles,
  children,
  ...restProps
}) => {
  const [fullscreen, setFullscreen] = useState<boolean>(defaultFullscreen);

  useEffect(() => {
    if (!open) {
      setFullscreen((prev) => {
        if (prev !== defaultFullscreen) {
          onFullscreenChange?.(defaultFullscreen);
        }
        return defaultFullscreen;
      });
    }
  }, [open, defaultFullscreen, onFullscreenChange]);

  const handleToggleFullscreen = useCallback(() => {
    setFullscreen((prev) => {
      const next = !prev;
      onFullscreenChange?.(next);
      return next;
    });
  }, [onFullscreenChange]);

  const mergedClassName = useMemo(
    () =>
      ['pm-workspace-modal', fullscreen ? 'pm-workspace-modal-fullscreen' : '', className]
        .filter(Boolean)
        .join(' '),
    [fullscreen, className],
  );

  const mergedWrapClassName = useMemo(
    () =>
      [fullscreen ? 'pm-workspace-modal-wrap-fullscreen' : '', wrapClassName]
        .filter(Boolean)
        .join(' ') || undefined,
    [fullscreen, wrapClassName],
  );

  const mergedClassNames = useMemo(() => {
    if (!bodyClassName) {
      return classNames;
    }
    return {
      ...classNames,
      body: [classNames?.body, bodyClassName].filter(Boolean).join(' '),
    };
  }, [classNames, bodyClassName]);

  const mergedStyles = useMemo(() => {
    if (!bodyStyle) {
      return styles;
    }
    return {
      ...styles,
      body: {
        ...styles?.body,
        ...bodyStyle,
      },
    };
  }, [styles, bodyStyle]);

  const modalTitle = renderWorkspaceHeader({
    title,
    subtitle,
    headerExtra,
    allowFullscreen,
    fullscreen,
    onToggleFullscreen: handleToggleFullscreen,
  });

  return (
    <Modal
      {...restProps}
      open={open}
      centered={centered}
      destroyOnClose={destroyOnClose}
      width={fullscreen ? '100vw' : defaultWidth}
      className={mergedClassName}
      wrapClassName={mergedWrapClassName}
      classNames={mergedClassNames}
      styles={mergedStyles}
      title={modalTitle}
    >
      {children}
    </Modal>
  );
};

export function WorkspaceModalForm<
  T = Record<string, any>,
  U = Record<string, any>,
>({
  title,
  subtitle,
  headerExtra,
  defaultWidth = 'min(880px, 94vw)',
  defaultFullscreen = false,
  allowFullscreen = true,
  bodyClassName,
  bodyStyle,
  onFullscreenChange,
  width,
  open,
  onOpenChange,
  modalProps,
  children,
  ...restProps
}: WorkspaceModalFormProps<T, U>) {
  const [fullscreen, setFullscreen] = useState<boolean>(defaultFullscreen);

  useEffect(() => {
    if (open === false) {
      setFullscreen((prev) => {
        if (prev !== defaultFullscreen) {
          onFullscreenChange?.(defaultFullscreen);
        }
        return defaultFullscreen;
      });
    }
  }, [open, defaultFullscreen, onFullscreenChange]);

  const handleToggleFullscreen = useCallback(() => {
    setFullscreen((prev) => {
      const next = !prev;
      onFullscreenChange?.(next);
      return next;
    });
  }, [onFullscreenChange]);

  const handleOpenChange = useCallback(
    (nextOpen: boolean) => {
      if (!nextOpen) {
        setFullscreen((prev) => {
          if (prev !== defaultFullscreen) {
            onFullscreenChange?.(defaultFullscreen);
          }
          return defaultFullscreen;
        });
      }
      onOpenChange?.(nextOpen);
    },
    [defaultFullscreen, onFullscreenChange, onOpenChange],
  );

  const mergedModalProps = useMemo<ModalFormProps<T, U>['modalProps']>(() => {
    const nextClassName = [
      'pm-workspace-modal',
      fullscreen ? 'pm-workspace-modal-fullscreen' : '',
      modalProps?.className,
    ]
      .filter(Boolean)
      .join(' ');

    const nextWrapClassName =
      [fullscreen ? 'pm-workspace-modal-wrap-fullscreen' : '', modalProps?.wrapClassName]
        .filter(Boolean)
        .join(' ') || undefined;

    const nextClassNames = bodyClassName
      ? {
          ...modalProps?.classNames,
          body: [modalProps?.classNames?.body, bodyClassName].filter(Boolean).join(' '),
        }
      : modalProps?.classNames;

    const nextStyles = bodyStyle
      ? {
          ...modalProps?.styles,
          body: {
            ...modalProps?.styles?.body,
            ...bodyStyle,
          },
        }
      : modalProps?.styles;

    return {
      centered: true,
      destroyOnClose: true,
      ...modalProps,
      className: nextClassName,
      wrapClassName: nextWrapClassName,
      classNames: nextClassNames,
      styles: nextStyles,
    };
  }, [fullscreen, modalProps, bodyClassName, bodyStyle]);

  const modalTitle = renderWorkspaceHeader({
    title,
    subtitle,
    headerExtra,
    allowFullscreen,
    fullscreen,
    onToggleFullscreen: handleToggleFullscreen,
  });

  return (
    <ModalForm<T, U>
      {...restProps}
      open={open}
      onOpenChange={handleOpenChange}
      width={fullscreen ? '100vw' : (width ?? defaultWidth)}
      title={modalTitle}
      modalProps={mergedModalProps}
    >
      {children}
    </ModalForm>
  );
}

export { WorkspaceModal };
export default WorkspaceModal;
