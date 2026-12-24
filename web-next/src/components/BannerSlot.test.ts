import { describe, expect, it } from 'vitest'
import { pushesItself } from '@/components/BannerSlot'

const UNIT = `<script async src="https://pagead2.googlesyndication.com/pagead/js/adsbygoogle.js?client=ca-pub-1"
     crossorigin="anonymous"></script>
<ins class="adsbygoogle" style="display:block" data-ad-client="ca-pub-1"
     data-ad-slot="1" data-ad-format="auto" data-full-width-responsive="true"></ins>
<script>
     (adsbygoogle = window.adsbygoogle || []).push({});
</script>`

describe('pushesItself', () => {
  it('is true for unit code as AdSense hands it out', () => {
    expect(pushesItself(UNIT)).toBe(true)
  })

  it('is false for a bare unit with no script of its own', () => {
    expect(
      pushesItself('<ins class="adsbygoogle" data-ad-slot="1"></ins>'),
    ).toBe(false)
  })

  it('is false for a direct-sold banner', () => {
    expect(pushesItself('<img src="/ads/a.png" alt="Bait shop">')).toBe(false)
  })
})
