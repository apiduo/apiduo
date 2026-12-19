import type { UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { SideDrawerSection } from '@/components/drawer-layout'
import { TagInput } from '@/components/tag-input'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import type { ModelFormInput, ModelFormValues } from '../../lib/model-form'
import type { Model } from '../../types'
import { ModelContractPanel } from './model-contract-panel'

/**
 * Selection fields the public catalog exposes.
 *
 * Kept out of the mutate drawer so the drawer keeps one hook line instead of
 * 150 lines of form markup: this block grows whenever the catalog gains a
 * field, and that growth should not touch an upstream file.
 */
export function ModelCatalogFields(props: {
  form: UseFormReturn<ModelFormInput, unknown, ModelFormValues>
  model?: Model | null
}) {
  const { form, model } = props
  const { t } = useTranslation()

  const fields = (
    <SideDrawerSection>
      <h3 className='text-sm font-semibold'>{t('Selection fields')}</h3>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Shown on the public model square. Leave a field empty to hide it there.'
        )}
      </p>

      <div className='grid grid-cols-2 gap-3'>
        <FormField
          control={form.control}
          name='context_length'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Context window')}</FormLabel>
              <FormControl>
                <Input
                  type='number'
                  min={0}
                  step={1024}
                  value={field.value ? String(field.value) : ''}
                  onChange={(event) =>
                    field.onChange(Number.parseInt(event.target.value) || 0)
                  }
                  placeholder='131072'
                />
              </FormControl>
              <FormMessage />
            </FormItem>
          )}
        />
        <FormField
          control={form.control}
          name='max_output_tokens'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Max output tokens')}</FormLabel>
              <FormControl>
                <Input
                  type='number'
                  min={0}
                  step={1024}
                  value={field.value ? String(field.value) : ''}
                  onChange={(event) =>
                    field.onChange(Number.parseInt(event.target.value) || 0)
                  }
                  placeholder='8192'
                />
              </FormControl>
              <FormMessage />
            </FormItem>
          )}
        />
      </div>

      <FormField
        control={form.control}
        name='input_modalities'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Input modalities')}</FormLabel>
            <FormControl>
              <TagInput
                value={field.value || []}
                onChange={field.onChange}
                placeholder='text, image, audio, video, file'
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='output_modalities'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Output modalities')}</FormLabel>
            <FormControl>
              <TagInput
                value={field.value || []}
                onChange={field.onChange}
                placeholder='text, image, audio, video'
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='capabilities'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Capabilities')}</FormLabel>
            <FormControl>
              <TagInput
                value={field.value || []}
                onChange={field.onChange}
                placeholder='function_calling, vision, reasoning, caching'
              />
            </FormControl>
            <FormDescription>
              {t(
                'Allowed: function_calling, streaming, vision, json_mode, structured_output, reasoning, system_prompt, web_search, code_interpreter, caching, embeddings'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='release_date'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Release date')}</FormLabel>
            <FormControl>
              <Input
                type='date'
                value={field.value || ''}
                onChange={field.onChange}
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='kind'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Kind')}</FormLabel>
            <FormControl>
              <NativeSelect
                value={field.value}
                onChange={(event) => field.onChange(event.target.value)}
              >
                <NativeSelectOption value='model'>
                  {t('Model (answers a model name)')}
                </NativeSelectOption>
                <NativeSelectOption value='tool'>
                  {t('Tool (fixed API sold by name)')}
                </NativeSelectOption>
                <NativeSelectOption value='file'>
                  {t('File (upload purpose)')}
                </NativeSelectOption>
              </NativeSelect>
            </FormControl>
            <FormDescription>
              {t(
                'Tools have no context window and do not answer /v1/chat/completions.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='license'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('License')}</FormLabel>
            <FormControl>
              <NativeSelect
                value={field.value || ''}
                onChange={(event) => field.onChange(event.target.value)}
              >
                <NativeSelectOption value=''>{t('Not set')}</NativeSelectOption>
                <NativeSelectOption value='open'>
                  {t('Open weights')}
                </NativeSelectOption>
                <NativeSelectOption value='closed'>
                  {t('Closed weights')}
                </NativeSelectOption>
              </NativeSelect>
            </FormControl>
            <FormDescription>
              {t('Open means the weights are downloadable and self-hostable.')}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
    </SideDrawerSection>
  )

  return (
    <>
      {fields}
      {model?.id ? <ModelContractPanel model={model} /> : null}
    </>
  )
}
