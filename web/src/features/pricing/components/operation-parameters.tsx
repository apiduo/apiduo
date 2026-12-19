import { useTranslation } from 'react-i18next'

import {
  StaticDataTable,
  staticDataTableClassNames as tableStyles,
} from '@/components/data-table'
import { Badge } from '@/components/ui/badge'
import { toIntlLocale } from '@/i18n/languages'
import type { OperationContractSummary } from '@/lib/operation-contracts'

import { parameterRows } from '../lib/operation-docs'

export function OperationParameters(props: {
  view?: OperationContractSummary
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const rows = props.view ? parameterRows(props.view, t, locale) : []
  const groups = {
    required: t('Required parameters'),
    optional: t('Optional parameters'),
    conditional: t('Conditionally supported'),
  }
  return (
    <section className='grid min-w-0 gap-3'>
      <h3 className='font-semibold'>{t('Request parameters')}</h3>
      {!rows.length && (
        <p className='text-muted-foreground'>
          {t('This model has no declared request parameters yet.')}
        </p>
      )}
      {(['required', 'optional', 'conditional'] as const).map((group) => {
        const data = rows.filter((row) => row.group === group)
        if (!data.length) return null
        return (
          <div key={group} className='grid min-w-0 gap-2'>
            <h4 className='text-xs font-medium'>{groups[group]}</h4>
            {group === 'conditional' && (
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Support for these parameters depends on the model and route.'
                )}
              </p>
            )}
            <StaticDataTable
              tableProps={{ 'aria-label': groups[group] }}
              className={tableStyles.sectionContainer}
              headerRowClassName={tableStyles.mutedHeaderRow}
              data={data}
              getRowKey={(row) => row.name}
              columns={[
                {
                  id: 'parameter',
                  header: t('Parameter'),
                  cellClassName: 'max-w-64 whitespace-normal',
                  cell: (row) => (
                    <div
                      className={row.name.includes('.') ? 'ps-3' : undefined}
                    >
                      <code className='break-all'>{row.name}</code>
                    </div>
                  ),
                },
                {
                  id: 'type',
                  header: t('Type'),
                  cell: (row) => (
                    <Badge variant='secondary'>
                      <code>{row.type}</code>
                    </Badge>
                  ),
                },
                {
                  id: 'constraints',
                  header: t('Default / range'),
                  cellClassName: 'min-w-32 max-w-64 whitespace-normal',
                  cell: (row) => (
                    <div className='grid gap-1 break-all'>
                      {row.constraints.length
                        ? row.constraints.map((part) => (
                            <code key={part}>{part}</code>
                          ))
                        : '—'}
                    </div>
                  ),
                },
                {
                  id: 'note',
                  header: t('Description'),
                  cellClassName:
                    'text-muted-foreground min-w-40 whitespace-normal',
                  cell: (row) => (
                    <div className='break-words'>
                      <span>{row.note || '—'}</span>
                    </div>
                  ),
                },
              ]}
            />
          </div>
        )
      })}
    </section>
  )
}
