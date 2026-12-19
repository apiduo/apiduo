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
})

export type SeatFormValues = z.infer<typeof seatFormSchema>
