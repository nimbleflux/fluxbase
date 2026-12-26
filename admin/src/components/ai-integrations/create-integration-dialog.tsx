import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import type { IntegrationProvider } from '@nimbleflux/fluxbase-sdk'
import { useFluxbaseClient } from '@nimbleflux/fluxbase-sdk-react'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'

interface CreateIntegrationDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
}

/** The web search providers that have an implementation behind them. */
type WebSearchProvider = Extract<IntegrationProvider, 'tavily' | 'searxng'>

/**
 * CreateIntegrationDialog — form for adding a new tool integration.
 * Specialized to web_search, with the fields switching on the provider.
 * When more integration types ship, the form should switch on
 * integration_type as well.
 *
 * The shape mirrors CreateProviderDialog. Secrets (api_key) are sent
 * plaintext to the server (over HTTPS) and encrypted at the storage
 * layer; they never appear in API responses afterward.
 */
export function CreateIntegrationDialog({
  open,
  onOpenChange,
}: CreateIntegrationDialogProps) {
  const client = useFluxbaseClient()
  const queryClient = useQueryClient()

  const [name, setName] = useState('')
  const [provider, setProvider] = useState<WebSearchProvider>('tavily')
  const [apiKey, setApiKey] = useState('')
  const [defaultDepth, setDefaultDepth] = useState<'basic' | 'advanced'>(
    'basic'
  )
  const [instanceUrl, setInstanceUrl] = useState('')
  const [language, setLanguage] = useState('')
  const [isDefault, setIsDefault] = useState(true)
  const [enabled, setEnabled] = useState(true)

  const createMutation = useMutation({
    mutationFn: () =>
      client.admin.ai.createIntegration({
        name,
        integration_type: 'web_search',
        provider,
        config:
          provider === 'searxng'
            ? {
                base_url: instanceUrl.trim(),
                ...(language.trim() ? { language: language.trim() } : {}),
              }
            : {
                ...(apiKey ? { api_key: apiKey } : {}),
                ...(defaultDepth ? { default_depth: defaultDepth } : {}),
              },
        enabled,
        is_default: isDefault,
      }),
    onSuccess: async () => {
      toast.success('Integration created')
      await queryClient.invalidateQueries({
        queryKey: ['ai-integrations'],
      })
      reset()
      onOpenChange(false)
    },
    onError: (error) =>
      toast.error(`Create failed: ${(error as Error).message}`),
  })

  const reset = () => {
    setName('')
    setProvider('tavily')
    setApiKey('')
    setDefaultDepth('basic')
    setInstanceUrl('')
    setLanguage('')
    setIsDefault(true)
    setEnabled(true)
  }

  const missingRequired =
    !name.trim() ||
    (provider === 'searxng' ? !instanceUrl.trim() : !apiKey.trim())

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>New Tool Integration</DialogTitle>
          <DialogDescription>
            Configure an external service that chatbot specialists can call.
            Currently supports web search via Tavily or a SearXNG instance.
          </DialogDescription>
        </DialogHeader>

        <div className='space-y-4'>
          <div className='space-y-2'>
            <Label htmlFor='name'>Name</Label>
            <Input
              id='name'
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder='Web search (prod)'
            />
          </div>

          <div className='space-y-2'>
            <Label htmlFor='provider'>Provider</Label>
            <Select
              value={provider}
              onValueChange={(v) => setProvider(v as WebSearchProvider)}
            >
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='tavily'>Tavily</SelectItem>
                <SelectItem value='searxng'>SearXNG (self-hosted)</SelectItem>
              </SelectContent>
            </Select>
          </div>

          {provider === 'searxng' ? (
            <>
              <div className='space-y-2'>
                <Label htmlFor='instanceUrl'>Instance URL</Label>
                <Input
                  id='instanceUrl'
                  type='url'
                  value={instanceUrl}
                  onChange={(e) => setInstanceUrl(e.target.value)}
                  placeholder='https://searx.example.com'
                />
                <p className='text-muted-foreground text-xs'>
                  No API key needed. The instance must allow the JSON output
                  format: add <code>json</code> to <code>search.formats</code>{' '}
                  in its <code>settings.yml</code>.
                </p>
              </div>

              <div className='space-y-2'>
                <Label htmlFor='language'>Result language</Label>
                <Input
                  id='language'
                  value={language}
                  onChange={(e) => setLanguage(e.target.value)}
                  placeholder='en-US (optional)'
                />
                <p className='text-muted-foreground text-xs'>
                  A SearXNG language code such as <code>en-US</code>,{' '}
                  <code>nl-NL</code> or <code>all</code>. Empty leaves it to the
                  instance&apos;s default.
                </p>
              </div>
            </>
          ) : (
            <>
              <div className='space-y-2'>
                <Label htmlFor='apiKey'>API Key</Label>
                <Input
                  id='apiKey'
                  type='password'
                  value={apiKey}
                  onChange={(e) => setApiKey(e.target.value)}
                  placeholder='tvly-...'
                />
                <p className='text-muted-foreground text-xs'>
                  Encrypted at rest. Never shown again after save.
                </p>
              </div>

              <div className='space-y-2'>
                <Label htmlFor='depth'>Default Search Depth</Label>
                <Select
                  value={defaultDepth}
                  onValueChange={(v) =>
                    setDefaultDepth(v as 'basic' | 'advanced')
                  }
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value='basic'>
                      Basic (faster, cheaper)
                    </SelectItem>
                    <SelectItem value='advanced'>
                      Advanced (slower, more thorough)
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </>
          )}

          <div className='flex items-center justify-between'>
            <Label htmlFor='default'>Set as default for web_search</Label>
            <Switch
              id='default'
              checked={isDefault}
              onCheckedChange={setIsDefault}
            />
          </div>

          <div className='flex items-center justify-between'>
            <Label htmlFor='enabled'>Enabled</Label>
            <Switch
              id='enabled'
              checked={enabled}
              onCheckedChange={setEnabled}
            />
          </div>
        </div>

        <DialogFooter>
          <Button variant='outline' onClick={() => onOpenChange(false)}>
            Cancel
          </Button>
          <Button
            disabled={createMutation.isPending || missingRequired}
            onClick={() => createMutation.mutate()}
          >
            {createMutation.isPending ? 'Creating...' : 'Create'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
