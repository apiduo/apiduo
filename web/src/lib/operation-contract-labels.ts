import type { TFunction } from 'i18next'

import type { OperationContractSummary } from './operation-contracts'

export function operationTitle(operation: string, t: TFunction): string {
  switch (operation) {
    case 'chat.completions':
      return t('Chat')
    case 'messages.create':
      return t('Messages')
    case 'responses.create':
      return t('Responses')
    case 'gemini.generate':
      return t('Gemini')
    case 'images.generate':
      return t('Images')
    case 'tools.search':
      return t('Search')
    case 'tools.fetch':
      return t('Fetch')
    case 'audio.speech':
      return t('Speech')
    case 'video.ark.create':
      return t('Video')
    case 'embeddings.create':
      return t('Embeddings')
    case 'rerank':
      return t('Rerank')
    default:
      return operation
  }
}

export function evidenceLabel(
  evidence: string | undefined,
  t: TFunction
): string {
  switch (evidence) {
    case 'explicit':
      return t('Configured')
    case 'alias':
      return t('Inherited')
    case 'declared':
      return t('Declared')
    case 'configured':
      return t('Configured route')
    case 'inferred':
      return t('Example')
    case 'conflict':
      return t('Needs review')
    default:
      return t('Pending confirmation')
  }
}

export function sourceLabel(
  source: OperationContractSummary['source'],
  t: TFunction
): string {
  switch (source) {
    case 'contract':
      return t('Configured for this model')
    case 'alias':
      return t('Inherited from primary model')
    case 'template':
      return t('Automatically matched')
  }
}

export function protocolLabel(mode: string | undefined, t: TFunction): string {
  switch (mode) {
    case 'native':
      return t('Native protocol')
    case 'converted':
      return t('Protocol conversion')
    case 'mixed':
      return t('Native and converted protocols')
    default:
      return t('Protocol unconfirmed')
  }
}

export function candidateReason(reason: string, t: TFunction): string {
  switch (reason) {
    case 'PROTOCOL_CONVERSION_LOSS':
      return t('Protocol conversion may limit some advanced fields.')
    case 'OPERATION_UNCONFIRMED':
      return t('The endpoint has not been confirmed.')
    case 'ENDPOINT_PATH_MISMATCH':
      return t(
        'Check the declared method and path against the standard request format.'
      )
    case 'OVERRIDE_EXCLUSIVE':
      return t('The saved override currently excludes this operation.')
    default:
      return reason
  }
}
