import { describe, expect, it } from 'vitest'
import { usageSummary } from './usage'

const source = {id: 'sub', observed: 1}
describe('subscription usage', () => {
  it('distinguishes zero from absent counters and unknown quota', () => {
    const view = usageSummary({...source, upload: '0', total: '0'})
    expect(view.up).not.toBe('—')
    expect([view.down, view.used, view.limit, view.remaining, view.expires]).toEqual(Array(5).fill('—'))
  })
  it('subtracts before rounding beyond the JS safe integer range', () => {
    expect(usageSummary({...source, upload:'9007199254740992', download:'1', total:'9007199254740994'}).remaining).toMatch(/^1 /)
  })
  it('does not show negative remaining traffic or invalid dates', () => {
    const view = usageSummary({...source, upload:'500', download:'100', total:'200', expire:1e15})
    expect(view.remaining).toMatch(/^0 /)
    expect(view.expires).toBe('—')
    expect(usageSummary({...source, upload:'-5', download:'0'}).used).toBe('—')
  })
})
