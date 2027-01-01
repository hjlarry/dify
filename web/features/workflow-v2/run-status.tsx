import type { Step } from './trace'
import { cn } from '@langgenius/dify-ui/cn'
import { useTranslation } from 'react-i18next'

export function RunStatus({ status }: { status: string }) {
  const { t } = useTranslation(['workflow'])
  const succeeded = status === 'succeeded'
  const busy = status === 'running' || status === 'retry'
  const labels: Record<string, string> = {
    running: t(($) => $['common.running']),
    succeeded: t(($) => $['tracing.status.succeeded']),
    failed: t(($) => $['tracing.status.failed']),
    stopped: t(($) => $['tracing.status.stopped']),
    paused: t(($) => $['tracing.status.paused']),
    exception: t(($) => $['tracing.status.exception']),
    interrupted: t(($) => $['studioV2.interrupted']),
    retry: t(($) => $['nodes.common.retry.retrying']),
  }
  return (
    <span
      className={cn(
        'inline-flex shrink-0 items-center gap-1 system-xs-medium',
        succeeded
          ? 'text-text-success'
          : busy
            ? 'text-text-accent'
            : status === 'paused' || status === 'stopped'
              ? 'text-text-tertiary'
              : 'text-text-destructive',
      )}
    >
      <span
        aria-hidden
        className={cn(
          'size-3.5',
          succeeded
            ? 'i-ri-checkbox-circle-fill'
            : busy
              ? 'i-ri-loader-4-line motion-safe:animate-spin'
              : 'i-ri-information-fill',
        )}
      />
      {labels[status] ?? status}
    </span>
  )
}

export function Metrics({ elapsed, tokens }: Pick<Step, 'elapsed' | 'tokens'>) {
  const { t } = useTranslation(['runLog'])
  return (
    <span className="inline-flex items-center gap-2 system-xs-regular text-text-tertiary tabular-nums">
      {elapsed !== undefined && (
        <span className="inline-flex items-center gap-0.5">
          <span className="sr-only">{t(($) => $['meta.time'])}</span>
          <span aria-hidden className="i-ri-time-line size-3" />
          {elapsed < 1 ? `${Math.round(elapsed * 1000)} ms` : `${elapsed.toFixed(2)} s`}
        </span>
      )}
      {tokens !== undefined && (
        <span className="inline-flex items-center gap-0.5">
          <span className="sr-only">{t(($) => $['meta.tokens'])}</span>
          <span aria-hidden className="i-ri-copper-coin-line size-3" />
          {tokens.toLocaleString()}
        </span>
      )}
    </span>
  )
}
