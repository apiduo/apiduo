import { useEffect, useId, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { DateTimePicker } from '@/components/datetime-picker'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
// APIDUO:log-cleanup:BEGIN
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
// APIDUO:log-cleanup:END
import { handleServerError } from '@/lib/handle-server-error'
import { createServerError } from '@/lib/server-error-message'

import {
  // APIDUO:log-cleanup:BEGIN
  estimateLogCleanup,
  type LogCleanupEstimate,
  // APIDUO:log-cleanup:END
  getCurrentLogCleanupTask,
  getSystemTask,
  startLogCleanupTask,
} from '../api'
import type { LogCleanupTask } from '../types'

const HOURS_IN_DAY = 24

const getDateHoursAgo = (hours: number) => {
  const date = new Date()
  date.setHours(date.getHours() - hours)
  return date
}

const getDateDaysAgo = (days: number) => getDateHoursAgo(days * HOURS_IN_DAY)

const quickSelectOptions = [
  {
    label: '24 hours ago',
    getValue: () => getDateHoursAgo(24),
  },
  {
    label: '7 days ago',
    getValue: () => getDateDaysAgo(7),
  },
  {
    label: '30 days ago',
    getValue: () => getDateDaysAgo(30),
  },
]

function isActiveLogCleanupTask(task: LogCleanupTask | null) {
  return task?.status === 'pending' || task?.status === 'running'
}

/**
 * The history log module of the log maintenance page. It deletes the logs
 * created before a chosen time as a background task and shows its progress.
 */
export function HistoryLogCleanup() {
  // APIDUO:log-cleanup:BEGIN
  const { t, i18n } = useTranslation()
  const [estimate, setEstimate] = useState<
    (LogCleanupEstimate & { target: number }) | null
  >(null)
  // APIDUO:log-cleanup:END
  const titleId = useId()
  const [purgeDate, setPurgeDate] = useState<Date | undefined>(() =>
    getDateDaysAgo(30)
  )
  const [isStartingLogCleanup, setIsStartingLogCleanup] = useState(false)
  const [logCleanupTask, setLogCleanupTask] = useState<LogCleanupTask | null>(
    null
  )
  const [showConfirmDialog, setShowConfirmDialog] = useState(false)

  useEffect(() => {
    let cancelled = false

    async function fetchCurrentLogCleanupTask() {
      try {
        const res = await getCurrentLogCleanupTask()
        if (!cancelled && res.success && res.data) {
          setLogCleanupTask(res.data)
        }
      } catch {
        /* ignore */
      }
    }

    fetchCurrentLogCleanupTask()

    return () => {
      cancelled = true
    }
  }, [])

  const purgeTimestamp = useMemo(() => {
    if (!purgeDate) return null
    return Math.floor(purgeDate.getTime() / 1000)
  }, [purgeDate])

  const formattedPurgeDate = useMemo(() => {
    if (!purgeDate) return ''
    return formatTimestampToDate(purgeDate.getTime(), 'milliseconds')
  }, [purgeDate])

  const logCleanupActive = isActiveLogCleanupTask(logCleanupTask)
  const logCleanupState = logCleanupTask?.state
  const logCleanupProgress = Math.min(
    100,
    Math.max(0, logCleanupState?.progress ?? 0)
  )
  const logCleanupProcessed = logCleanupState?.processed ?? 0
  const logCleanupTotal = logCleanupState?.total ?? 0
  const logCleanupTaskId = logCleanupTask?.task_id

  useEffect(() => {
    if (!logCleanupTaskId || !logCleanupActive) return

    let cancelled = false
    const interval = window.setInterval(async () => {
      try {
        const res = await getSystemTask(logCleanupTaskId)
        if (cancelled || !res.success || !res.data) return

        setLogCleanupTask(res.data)
        if (!isActiveLogCleanupTask(res.data)) {
          if (res.data.status === 'succeeded') {
            const count =
              res.data.result?.deleted_count ?? res.data.state?.processed ?? 0
            toast.success(
              count > 0
                ? t('{{count}} log entries removed.', { count })
                : t('No log entries matched the selected time.')
            )
          } else if (res.data.status === 'failed') {
            handleServerError(res.data, t('Failed to clean logs'))
          }
        }
      } catch {
        /* keep polling */
      }
    }, 1000)

    return () => {
      cancelled = true
      window.clearInterval(interval)
    }
  }, [logCleanupActive, logCleanupTaskId, t])

  // APIDUO:log-cleanup:BEGIN
  const handleRequestCleanLogs = async () => {
    // APIDUO:log-cleanup:END
    if (!purgeTimestamp) {
      toast.error(t('Select a timestamp before clearing logs.'))
      return
    }

    // APIDUO:log-cleanup:BEGIN
    setIsStartingLogCleanup(true)
    try {
      const res = await estimateLogCleanup(purgeTimestamp)
      if (
        !res.success ||
        !res.data ||
        !Number.isSafeInteger(res.data.estimated_rows) ||
        res.data.estimated_rows < 0 ||
        typeof res.data.confirm_required !== 'boolean'
      ) {
        throw createServerError(res, t('Failed to clean logs'))
      }
      setEstimate({ ...res.data, target: purgeTimestamp })
      setShowConfirmDialog(true)
    } catch (error) {
      handleServerError(error, t('Failed to clean logs'))
    } finally {
      setIsStartingLogCleanup(false)
    }
    // APIDUO:log-cleanup:END
  }

  const handleCleanLogs = async () => {
    if (!purgeTimestamp) {
      toast.error(t('Select a timestamp before clearing logs.'))
      return
    }

    setIsStartingLogCleanup(true)
    try {
      // APIDUO:log-cleanup:BEGIN
      if (estimate?.target !== purgeTimestamp) return
      const res = await startLogCleanupTask(
        purgeTimestamp,
        estimate.confirm_required
      )
      // APIDUO:log-cleanup:END
      if (!res.success) {
        throw createServerError(res, t('Failed to clean logs'))
      }
      if (!res.data) {
        throw new Error(t('Failed to clean logs'))
      }
      setLogCleanupTask(res.data)
      setShowConfirmDialog(false)
      toast.success(t('Log cleanup task started.'))
    } catch (error) {
      const message =
        error instanceof Error ? error.message : t('Failed to clean logs')
      handleServerError(error, message)
    } finally {
      setIsStartingLogCleanup(false)
    }
  }

  return (
    <div
      role='group'
      aria-labelledby={titleId}
      className='flex min-w-0 flex-col gap-4'
    >
      <div>
        <h4 id={titleId} className='font-medium'>
          {t('Clean history logs')}
        </h4>
        <p className='text-muted-foreground mt-1 text-xs'>
          {t('Remove all log entries created before the selected timestamp.')}
        </p>
      </div>
      <DateTimePicker value={purgeDate} onChange={setPurgeDate} />
      <div className='flex flex-wrap gap-3'>
        {quickSelectOptions.map((option) => (
          <Button
            key={option.label}
            type='button'
            variant='outline'
            onClick={() => setPurgeDate(option.getValue())}
          >
            {t(option.label)}
          </Button>
        ))}
        <Button
          type='button'
          variant='destructive'
          onClick={handleRequestCleanLogs}
          disabled={isStartingLogCleanup || logCleanupActive}
        >
          {isStartingLogCleanup || logCleanupActive
            ? t('Cleaning...')
            : t('Clean logs')}
        </Button>
      </div>
      {logCleanupTask && (
        <div className='rounded-md border p-3'>
          <div className='mb-2 flex items-center justify-between gap-3 text-sm'>
            <span className='font-medium'>{t('Log cleanup progress')}</span>
            <span className='text-muted-foreground tabular-nums'>
              {logCleanupProgress}%
            </span>
          </div>
          <Progress value={logCleanupProgress} />
          <div className='text-muted-foreground mt-2 text-xs'>
            {t('{{processed}} of {{total}} log entries processed.', {
              processed: logCleanupProcessed,
              total: logCleanupTotal,
            })}
          </div>
          {logCleanupTask.status === 'failed' && logCleanupTask.error && (
            <div className='text-destructive mt-2 text-xs'>
              {logCleanupTask.error}
            </div>
          )}
        </div>
      )}

      {/* APIDUO:log-cleanup:BEGIN */}
      <AlertDialog
        open={showConfirmDialog && estimate?.target === purgeTimestamp}
        onOpenChange={setShowConfirmDialog}
      >
        {/* APIDUO:log-cleanup:END */}
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('Confirm log cleanup')}</AlertDialogTitle>
            <AlertDialogDescription>
              {formattedPurgeDate
                ? t(
                    'This will permanently remove all log entries created before {{date}}.',
                    { date: formattedPurgeDate }
                  )
                : t(
                    'This will permanently remove log entries before the selected timestamp.'
                  )}{' '}
              {/* APIDUO:log-cleanup:BEGIN */}
              {estimate &&
                t('Estimated log entries to delete: {{rows}}.', {
                  rows: formatNumber(
                    estimate.estimated_rows,
                    toIntlLocale(i18n.resolvedLanguage || i18n.language)
                  ),
                })}{' '}
              {/* APIDUO:log-cleanup:END */}
              {t('This action cannot be undone.')}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={isStartingLogCleanup}>
              {t('Cancel')}
            </AlertDialogCancel>
            <AlertDialogAction
              variant='destructive'
              onClick={handleCleanLogs}
              disabled={isStartingLogCleanup}
            >
              {isStartingLogCleanup ? t('Cleaning...') : t('Delete logs')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}
