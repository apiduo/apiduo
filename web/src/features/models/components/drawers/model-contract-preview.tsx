/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { StatusBadge } from '@/components/status-badge'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { OperationParameters } from '@/features/pricing/components/operation-parameters'
import {
  parameterRows,
  requestExample,
  operationNotices,
} from '@/features/pricing/lib/operation-docs'
import { toIntlLocale } from '@/i18n/languages'
import type { OperationContractSummary } from '@/lib/operation-contracts'

import type { ContractIssue, ContractPreviewResult } from '../../api-contracts'

export function ContractIssues(props: { issues: ContractIssue[] }) {
  return (
    <Alert variant='destructive'>
      <AlertDescription>
        <ul className='grid gap-2 break-words'>
          {props.issues.map((issue) => (
            <li key={`${issue.code}-${issue.field}-${issue.message}`}>
              <code>{issue.code}</code> <code>{issue.field}</code>
              <div>{issue.message}</div>
              {issue.hint && (
                <div className='text-muted-foreground'>{issue.hint}</div>
              )}
            </li>
          ))}
        </ul>
      </AlertDescription>
    </Alert>
  )
}

function Projection(props: { value: Record<string, unknown> }) {
  return (
    <pre className='bg-muted max-h-60 overflow-auto rounded-md p-3 text-xs'>
      {JSON.stringify(props.value, null, 2)}
    </pre>
  )
}

export function PublishedOperation({
  operation,
}: {
  operation: OperationContractSummary
}) {
  const { t } = useTranslation()
  const example = requestExample(operation, false)
  return (
    <details className='min-w-0 text-sm'>
      <summary className='cursor-pointer font-medium'>
        {operation.method} {operation.path}
      </summary>
      <div className='mt-3 grid min-w-0 gap-3'>
        <OperationParameters view={operation} />
        {operationNotices(operation, t).map((notice) => (
          <p key={notice}>{notice}</p>
        ))}
        {example && <Projection value={example.body} />}
      </div>
    </details>
  )
}

export function ModelContractPreview(props: { result: ContractPreviewResult }) {
  const { t, i18n } = useTranslation()
  const { result } = props
  if (!result.valid) return <ContractIssues issues={result.errors} />
  const { effective, projections } = result
  const request = projections.request_example
  const body = request?.body ?? projections.example
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const notices = operationNotices({ ...effective, example: body }, t)
  return (
    <div className='grid min-w-0 grid-cols-1 gap-2'>
      <StatusBadge
        variant='success'
        copyable={false}
        label={t('Valid contract')}
      />
      <StaticDataTable
        data={parameterRows(effective, t, locale)}
        getRowKey={(row) => row.name}
        columns={[
          { id: 'name', header: t('Parameter'), cell: (row) => row.name },
          { id: 'type', header: t('Type'), cell: (row) => row.type },
          {
            id: 'constraints',
            header: t('Parameter constraints'),
            cell: (row) => row.constraints.join(' · ') || '—',
          },
          {
            id: 'required',
            header: t('Required'),
            cell: (row) => {
              if (row.group === 'conditional') {
                return t('Conditionally supported')
              }
              return row.group === 'required' ? t('Yes') : t('No')
            },
          },
          {
            id: 'source',
            header: t('Source'),
            cell: (param) => (
              <Badge
                variant={param.source === 'override' ? 'secondary' : 'outline'}
              >
                {param.source === 'override' ? t('Override') : t('Template')}
              </Badge>
            ),
          },
          {
            id: 'note',
            header: t('Note'),
            cell: (param) => param.note || '—',
          },
        ]}
      />
      <h4 className='text-sm font-medium'>{t('Example')}</h4>
      {request && (
        <code className='break-all'>
          {request.method} {request.path}
        </code>
      )}
      {notices.map((notice) => (
        <p key={notice} className='text-muted-foreground text-xs'>
          {notice}
        </p>
      ))}
      <Projection value={body} />
      <details className='min-w-0'>
        <summary className='cursor-pointer text-sm font-medium'>
          {t('MCP parameters')}
        </summary>
        <Projection value={projections.mcp_parameters} />
      </details>
      <details className='min-w-0'>
        <summary className='cursor-pointer text-sm font-medium'>
          {t('JSON schema')}
        </summary>
        <Projection value={projections.json_schema} />
      </details>
    </div>
  )
}
