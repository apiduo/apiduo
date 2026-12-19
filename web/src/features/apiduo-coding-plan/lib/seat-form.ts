import { z } from 'zod'

export const seatFormSchema = z.object({
  name: z
    .string()
    .trim()
    .refine((value) => !!value && [...value].length <= 64),
  note: z
    .string()
    .trim()
    .refine((value) => [...value].length <= 255),
  kind: z.enum(['personal', 'project', 'service']),
  budget_mode: z.enum(['shared', 'soft', 'enforced']),
  amount: z.string(),
  concurrency_limit: z
    .string()
    .trim()
    .refine(
      (value) => /^\d*$/.test(value) && Number(value) <= 1000,
      'Concurrency limit must be an integer between 0 and 1000'
    ),
})

export type SeatFormValues = z.infer<typeof seatFormSchema>
