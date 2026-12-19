import { z } from 'zod'

export const concurrencyFormSchema = z.object({
  limit: z
    .string()
    .refine(
      (value) =>
        /^\d+$/.test(value) && Number(value) >= 1 && Number(value) <= 1000
    ),
  reason: z
    .string()
    .trim()
    .refine((value) => value.length > 0 && [...value].length <= 200),
})

export type ConcurrencyFormValues = z.infer<typeof concurrencyFormSchema>
