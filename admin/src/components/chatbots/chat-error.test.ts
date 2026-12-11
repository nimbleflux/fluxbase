import { describe, expect, it } from 'vitest'
import { formatChatError } from './chat-error'

describe('formatChatError', () => {
  it('is the error alone when the server sent no detail', () => {
    expect(formatChatError('Error generating response')).toBe(
      'Error: Error generating response'
    )
    expect(formatChatError('Error generating response', undefined)).toBe(
      'Error: Error generating response'
    )
  })

  it('is the error alone when the detail is blank', () => {
    expect(formatChatError('Error generating response', '  \n')).toBe(
      'Error: Error generating response'
    )
  })

  it('puts the provider message under the error when there is a detail', () => {
    expect(
      formatChatError(
        'Error generating response',
        '  openai returned status 400: no credits  '
      )
    ).toBe(
      'Error: Error generating response\n\nopenai returned status 400: no credits'
    )
  })
})
