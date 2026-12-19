import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { StatusBadge } from '@/components/status-badge'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'

import type {
  ContractIssue,
  ContractParamSpec,
  ContractPreviewResult,
} from '../../api-contracts'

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

function constraints(param: ContractParamSpec): string {
  const parts: string[] = []
  if (param.enum) parts.push(param.enum.join(', '))
  for (const key of ['min', 'max', 'max_chars', 'max_items'] as const) {
    if (param[key] != null) parts.push(`${key}=${param[key]}`)
  }
  return parts.join(' · ') || '—'
}

function Projection(props: { value: Record<string, unknown> }) {
  return (
    <pre className='bg-muted max-h-60 overflow-auto rounded-md p-3 text-xs'>
      {JSON.stringify(props.value, null, 2)}
    </pre>
  )
}

export function ModelContractPreview(props: { result: ContractPreviewResult }) {
  const { t, i18n } = useTranslation()
  const { result } = props
  if (!result.valid) return <ContractIssues issues={result.errors} />
  const { effective, projections } = result
  return (
    <div className='grid min-w-0 grid-cols-1 gap-2'>
      {/* The existing translation of "Valid" describes a subscription period. */}
      <StatusBadge
        variant='success'
        copyable={false}
        label={i18n.language === 'en' ? t('Valid') : t('Valid contract')}
      />
      <StaticDataTable
        data={Object.entries(effective.params)}
        getRowKey={([name]) => name}
        columns={[
          { id: 'name', header: t('Parameter'), cell: ([name]) => name },
          { id: 'type', header: t('Type'), cell: ([, param]) => param.type },
          {
            id: 'constraints',
            header: t('Parameter constraints'),
            cell: ([, param]) => constraints(param),
          },
          {
            id: 'required',
            header: t('Required'),
            cell: ([, param]) => (param.required ? t('Yes') : t('No')),
          },
          {
            id: 'source',
            header: t('Source'),
            cell: ([, param]) => (
              <Badge
                variant={param.source === 'override' ? 'secondary' : 'outline'}
              >
                {param.source === 'override' ? t('Override') : t('Template')}
              </Badge>
            ),
          },
          {
            id: 'default',
            header: t('Default'),
            cell: ([, param]) => JSON.stringify(param.default) ?? '—',
          },
          {
            id: 'note',
            header: t('Note'),
            cell: ([, param]) => param.note || '—',
          },
        ]}
      />
      <h4 className='text-sm font-medium'>{t('Example')}</h4>
      <Projection value={projections.example} />
      <h4 className='text-sm font-medium'>{t('MCP parameters')}</h4>
      <Projection value={projections.mcp_parameters} />
      <details className='min-w-0'>
        <summary className='cursor-pointer text-sm font-medium'>
          {t('JSON schema')}
        </summary>
        <Projection value={projections.json_schema} />
      </details>
    </div>
  )
}
