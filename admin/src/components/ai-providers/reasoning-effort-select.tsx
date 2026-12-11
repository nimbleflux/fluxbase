import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

// Radix rejects an empty string as an item value, so "leave it to the
// provider" has a sentinel here and reaches the caller as "".
const DEFAULT = 'default'

const EFFORTS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max']

interface ReasoningEffortSelectProps {
  id: string
  /** The provider's reasoning effort; empty leaves the choice to the provider. */
  value: string
  onValueChange: (effort: string) => void
}

export function ReasoningEffortSelect({
  id,
  value,
  onValueChange,
}: ReasoningEffortSelectProps) {
  return (
    <div>
      <Label htmlFor={id}>Reasoning Effort</Label>
      <Select
        value={value || DEFAULT}
        onValueChange={(effort) =>
          onValueChange(effort === DEFAULT ? '' : effort)
        }
      >
        <SelectTrigger id={id} className='w-full'>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={DEFAULT}>Provider default (not sent)</SelectItem>
          {EFFORTS.map((effort) => (
            <SelectItem key={effort} value={effort}>
              {effort}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      <p className='text-muted-foreground text-xs'>
        Sent as reasoning_effort. Models that reason by default (OpenAI&apos;s
        GPT-5.6 and GPT-6) refuse function calls on Chat Completions unless this
        is &quot;none&quot;. GPT-6.2 models reject &quot;none&quot; and need the
        Responses API for tool calls.
      </p>
    </div>
  )
}
