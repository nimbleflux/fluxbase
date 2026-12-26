import { useEffect, useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import type { ToolIntegration } from '@nimbleflux/fluxbase-sdk'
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
import { Switch } from '@/components/ui/switch'

interface EditIntegrationDialogProps {
  integration: ToolIntegration | null
  onOpenChange: (open: boolean) => void
}

/**
 * EditIntegrationDialog — form for editing an existing tool integration.
 *
 * Tavily: the API key field shows "***masked***" when the integration
 * already has a key. Leaving the field unchanged (or sending the mask
 * back) preserves the existing encrypted value. Entering new text
 * overwrites.
 *
 * SearXNG: there is no key; the instance URL and result language are
 * edited instead.
 */
export function EditIntegrationDialog({
  integration,
  onOpenChange,
}: EditIntegrationDialogProps) {
  const client = useFluxbaseClient()
  const queryClient = useQueryClient()

  const isSearXNG = integration?.provider === 'searxng'

  const [name, setName] = useState('')
  const [apiKey, setApiKey] = useState('')
  const [instanceUrl, setInstanceUrl] = useState('')
  const [language, setLanguage] = useState('')
  const [enabled, setEnabled] = useState(true)

  // Sync local state when integration prop changes
  useEffect(() => {
    if (integration) {
      setName(integration.name)
      setApiKey(integration.config?.api_key ? '***masked***' : '')
      setInstanceUrl(integration.config?.base_url ?? '')
      setLanguage(integration.config?.language ?? '')
      setEnabled(integration.enabled)
    }
  }, [integration])

  const updateMutation = useMutation({
    mutationFn: () =>
      client.admin.ai.updateIntegration(integration!.id, {
        name,
        config: isSearXNG
          ? { base_url: instanceUrl.trim(), language: language.trim() }
          : // ponytail: server treats "***masked***" as "preserve existing"
            { api_key: apiKey },
        enabled,
      }),
    onSuccess: async () => {
      toast.success('Integration updated')
      await queryClient.invalidateQueries({
        queryKey: ['ai-integrations'],
      })
      onOpenChange(false)
    },
    onError: (error) =>
      toast.error(`Update failed: ${(error as Error).message}`),
  })

  if (!integration) return null

  const missingRequired = isSearXNG && !instanceUrl.trim()

  return (
    <Dialog open={!!integration} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Edit Integration</DialogTitle>
          <DialogDescription>
            {integration.read_only
              ? 'This integration is read-only (configured via env/YAML). Changes here will be rejected by the server.'
              : `Provider: ${integration.provider} · Type: ${integration.integration_type}`}
          </DialogDescription>
        </DialogHeader>

        <div className='space-y-4'>
          <div className='space-y-2'>
            <Label htmlFor='edit-name'>Name</Label>
            <Input
              id='edit-name'
              value={name}
              onChange={(e) => setName(e.target.value)}
              disabled={integration.read_only}
            />
          </div>

          {isSearXNG ? (
            <>
              <div className='space-y-2'>
                <Label htmlFor='edit-instanceUrl'>Instance URL</Label>
                <Input
                  id='edit-instanceUrl'
                  type='url'
                  value={instanceUrl}
                  onChange={(e) => setInstanceUrl(e.target.value)}
                  placeholder='https://searx.example.com'
                  disabled={integration.read_only}
                />
              </div>

              <div className='space-y-2'>
                <Label htmlFor='edit-language'>Result language</Label>
                <Input
                  id='edit-language'
                  value={language}
                  onChange={(e) => setLanguage(e.target.value)}
                  placeholder='en-US (optional)'
                  disabled={integration.read_only}
                />
                <p className='text-muted-foreground text-xs'>
                  Empty leaves it to the instance&apos;s default.
                </p>
              </div>
            </>
          ) : (
            <div className='space-y-2'>
              <Label htmlFor='edit-apiKey'>API Key</Label>
              <Input
                id='edit-apiKey'
                type='password'
                value={apiKey}
                onChange={(e) => setApiKey(e.target.value)}
                placeholder='Enter new key to replace'
                disabled={integration.read_only}
              />
              <p className='text-muted-foreground text-xs'>
                {integration.config?.api_key
                  ? 'Leave unchanged to preserve existing key.'
                  : 'No key set.'}
              </p>
            </div>
          )}

          <div className='flex items-center justify-between'>
            <Label htmlFor='edit-enabled'>Enabled</Label>
            <Switch
              id='edit-enabled'
              checked={enabled}
              onCheckedChange={setEnabled}
              disabled={integration.read_only}
            />
          </div>
        </div>

        <DialogFooter>
          <Button variant='outline' onClick={() => onOpenChange(false)}>
            Cancel
          </Button>
          <Button
            disabled={
              updateMutation.isPending ||
              integration.read_only ||
              missingRequired
            }
            onClick={() => updateMutation.mutate()}
          >
            {updateMutation.isPending ? 'Saving...' : 'Save'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
