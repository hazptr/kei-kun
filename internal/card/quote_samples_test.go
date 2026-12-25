package card

import (
	"context"
	"image"
	"image/color"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/msgtext"
)

// noNames knows member 1 and channel 2.
type noNames struct{}

func (noNames) User(id snowflake.ID) (string, bool)    { return "Rowan", id == 1 }
func (noNames) Role(snowflake.ID) (string, bool)       { return "", false }
func (noNames) Channel(id snowflake.ID) (string, bool) { return "book-club", id == 2 }

func textOf(s string) msgtext.Text {
	return msgtext.Parse(s, noNames{}, msgtext.Words{Unknown: "unknown"})
}

// quoteOf is a quote of a message by a made-up member.
func quoteOf(name, user, content string) *Quote {
	return &Quote{Person: Person{Name: name, Username: user, Seed: 5}, Text: textOf(content), Emoji: map[snowflake.ID]*image.RGBA{7: genEmoji()}}
}

// genEmoji is a round yellow face on nothing.
func genEmoji() *image.RGBA {
	c := &canvas{img: image.NewRGBA(image.Rect(0, 0, EmojiPx, EmojiPx)), scale: EmojiPx / 32.0, pen: &pen{}}
	c.round(1, 1, 30, 30, 15, flat(rgb(0xffd34d)))
	c.round(8, 11, 5, 6, 2.5, flat(rgb(0x222222)))
	c.round(19, 11, 5, 6, 2.5, flat(rgb(0x222222)))
	c.round(10, 21, 12, 2.5, 1.2, flat(rgb(0x222222)))
	return c.img
}

const (
	quoteShort = "I don't have a backlog. I have a museum."
	quoteMid   = "I said one chapter before bed. It is now 5 in the morning, the hero has lost an arm, two friends and his sword, and I have a dentist appointment at eight. I regret nothing except the dentist."
	quoteLong  = "Okay so here is my theory. The old librarian isn't dead, because every time someone opens the red book there is a small lamp in the background, and it's lit in exactly four panels. In the first arc it stands on the left. After the flood it is on the right, which makes no sense unless somebody moved it, and nobody else has the key. Then look at the cover of the third volume: same lamp, same scratch on the glass, but now there are two chairs. Two! The author has never drawn an extra chair by accident. So either the librarian has a guest, or he is teaching someone, and I think we already met that someone in the bakery scene, the one everybody called filler. Reread it and count the lamps yourself."
)

// quoteSample is a sample quote.
type quoteSample struct{ file, name, user, content string }

// quoteSamples are the mockup's cases, every script and the hard ones.
func quoteSamples() []quoteSample {
	const name, user = "Juniper", "juniper.reads"
	return []quoteSample{
		{"01-short", name, user, quoteShort},
		{"02-middle", name, user, quoteMid},
		{"03-long-cut", name, user, quoteLong},
		{"04-spoiler-struck", name, user, "The one behind it all is ||the old librarian||. ~~I called it.~~ I guessed it."},
		{"05-custom-emoji", name, user, "new chapter in an hour <:cool:7><:cool:7> 🎉"},
		{"06-only-emoji", name, user, "💀💀💀"},
		{"07-quoted-words", name, user, "> nobody rereads the first volume\nI have three copies of it."},
		{"08-japanese", "春野ミオ", "mio.haruno", "一話だけ読むつもりだったのに、気づいたら朝でした。"},
		{"09-korean", "한별", "hanbyeol", "딱 한 화만 보려고 했는데 벌써 아침이에요."},
		{"10-arabic", "ليلى", "layla.reads", "قلت فصل واحد فقط، والآن طلع الصباح."},
		{"11-thai", "ฟ้าใส", "fahsai", "ว่าจะอ่านแค่ตอนเดียว รู้ตัวอีกทีก็เช้าแล้ว"},
		{"12-one-word", name, user, "no"},
		{"13-list", name, user, "# Reading order\n1. The red book\n2. The *blue* book\n   - only the first half\n3. Sleep"},
		{"14-code", name, user, "Works for me:\n```go\nfor _, b := range books {\n    read(b)\n}\n```\nbut `**this**` doesn't."},
		{"15-mentions", name, user, "<@1> said in <#2> at <t:1766678400:f> that <@9> is right"},
		{"16-link", name, user, "[The interview](https://news.example/a) says no, but https://forum.example/threads/the-librarian-is-alive-and-here-is-why-i-think-so/page-12?sort=oldest#post-88 says yes"},
		{"17-long-word", name, user, "A" + strings.Repeat("ha", 90) + "!"},
		{"18-chinese", "林小雨", "xiaoyu", "我说只看一话，结果现在已经早上五点了，主角失去了一只手臂、两个朋友和他的剑，而我八点还要去看牙医。"},
		{"19-hebrew-mixed", "נועה", "noa.reads", "קראתי 3 פרקים של The Red Book (המהדורה השנייה) ב-24 שעות, וזה היה שווה 100%!"},
		{"20-arabic-long", "ليلى", "layla.reads", "قلت إنني سأقرأ فصلًا واحدًا قبل النوم. الساعة الآن 5 صباحًا، وقد فقد البطل ذراعه وصديقين وسيفه في Chapter 12، ولدي موعد عند طبيب الأسنان الساعة 8:30."},
		{"21-latin-with-hebrew", name, user, "The word שלום 123 means hello, and (סוף) means the end."},
		{"22-hindi", "अनन्या", "ananya", "मैंने कहा था कि सोने से पहले बस एक अध्याय पढ़ूँगी, और अब सुबह के पाँच बज गए हैं।"},
		{"23-bengali-tamil", "রিয়া", "riya", "আমি শুধু একটা অধ্যায় পড়ব বলেছিলাম।\nஒரு அத்தியாயம் மட்டும் படிக்கலாம் என்று நினைத்தேன்."},
		{"24-more-indic", name, user, "ఒక్క అధ్యాయం మాత్రమే\nಒಂದೇ ಒಂದು ಅಧ್ಯಾಯ\nഒരു അധ്യായം മാത്രം\nએક જ પ્રકરણ\nਸਿਰਫ਼ ਇੱਕ ਅਧਿਆਇ\nඑක පරිච්ඡේදයක් විතරයි"},
		{"25-burmese-khmer-lao", name, user, "အခန်းတစ်ခန်းပဲ ဖတ်မယ်လို့ ပြောခဲ့တာ\nខ្ញុំថានឹងអានតែមួយជំពូកទេ\nວ່າຈະອ່ານພຽງຕອນດຽວ"},
		{"26-cyrillic-greek", "Дмитрий", "dmitri", "Я сказал: одну главу перед сном. Уже пять утра.\nΜόνο ένα κεφάλαιο, είπα."},
		{"27-georgian-armenian", name, user, "მხოლოდ ერთი თავი ძილის წინ.\nՄիայն մեկ գլուխ քնելուց առաջ։"},
		{"28-vietnamese", "Thảo", "thao", "Chỉ đọc một chương trước khi ngủ thôi, vậy mà trời đã sáng rồi."},
		{"29-stacked-marks", "Z̸̡̢̛͓a̷̧̛̮l̶͉̃g̴̝̎o", "zalgo", "h̸̡̪̯ͨ͊̽̅̾̎e̶̛͚̖͔̙̼͚̻ͣ̌̀c͚̖̼̍̈́ͭo̷̞̫̩̟̼̎̀m̨͎͎̺e̯ͪs"},
		{"30-table-flip", name, user, "(╯°□°)╯︵ ┻━┻ 5 ≠ 6, π ≈ 3.14, √2 ≤ ∞ ♪ ★ ʕ•ᴥ•ʔ ¯\\\\_(ツ)\\_/¯"},
		{"31-emoji", name, user, "👩‍🚀 🇧🇷 ❤️‍🔥 1️⃣ 👍🏽 🏴‍☠️ all in one line, and :this: isn't one"},
		{"32-all-struck", name, user, "~~I have read every volume of the red book twice, and I would do it again tomorrow.~~ No."},
		{"33-combining-line", name, user, "I d̶o̶n̶'̶t̶ love it"},
		{"34-spoiler-long", name, user, "||" + quoteMid + "|| was the ending"},
		{"35-quoted-lines", name, user, "> the lamp is on the left\n> \n> and nobody has the key, not even the baker, who has had it since the flood\nSo who moved it?\n> not me\nHm."},
		{"36-quoted-arabic", "ليلى", "layla.reads", "> لا أحد يعيد قراءة المجلد الأول\nلدي ثلاث نسخ منه."},
		{"37-lines", name, user, "one\ntwo\n\n\nthree\nfour"},
		{"38-many-lines", name, user, strings.Repeat("line\n\n", 40)},
		{"39-long-names", "Bartholomew Wintergreen-Ashworth of", strings.Repeat("m", 32), quoteShort},
		{"40-no-name", "\u3164", "juniper.reads", quoteShort},
		{"41-one-letter", "J", "j_", "W"},
		{"42-emoji-lines", name, user, strings.Repeat("😀", 200)},
		{"43-overrides", name, user, "I \u202eevol\u202c this\u200b book, ex\u2066actly\u2069 as it is"},
		{"44-emoji-names", name, user, "<:cool:7> <:gone:8> with one that didn't come"},
		{"45-arabic-spoiler", "ليلى", "layla.reads", "القاتل هو ||أمين المكتبة|| كما ~~توقعت~~ <:cool:7> خمنت"},
	}
}

// TestQuoteSamples writes the sample quotes to the directory CARD_SAMPLES names.
func TestQuoteSamples(t *testing.T) {
	t.Parallel()
	if os.Getenv("CARD_SAMPLES") == "" {
		t.Skip("CARD_SAMPLES not set")
	}
	r := NewRenderer()
	draw := func(file string, th Theme, v *Quote) {
		b, err := r.Quote(t.Context(), th, v)
		save(t, "quote-"+file, b, err)
	}
	glow := Theme{Accent: rgb(0x6d7cff), Background: BackgroundGlow}
	for i, s := range quoteSamples() {
		v := quoteOf(s.name, s.user, s.content)
		v.Avatar = genAvatar(float64(i), QuoteAvatarPx)
		if s.file == "40-no-name" {
			v.Avatar = nil
		}
		draw(s.file, glow, v)
	}
	white := func(context.Context) (image.Image, error) {
		return paint(300, 300, 1, func(float64, float64) color.RGBA { return rgb(0xffffff) }), nil
	}
	photo := func(context.Context) (image.Image, error) {
		return paint(840, 820, 1, func(x, y float64) color.RGBA {
			return mix(rgb(0xffd9a0), rgb(0x2f6f9f), 0.5+0.5*math.Sin(x/90+y/60))
		}), nil
	}
	for _, c := range []struct{ size, content string }{{"short", quoteShort}, {"middle", quoteMid + "\n> ||and|| so on"}, {"long", quoteLong}} {
		v := quoteOf("Juniper", "juniper.reads", c.content)
		v.Avatar = genAvatar(3, QuoteAvatarPx)
		for _, bg := range allBuiltins() {
			draw("look-"+string(bg)+"-"+c.size, Theme{Accent: rgb(0x14b8a6), Background: bg}, v)
		}
		draw("look-white-image-"+c.size, Theme{Accent: rgb(0xff4d5e), Background: BackgroundCustom, Custom: white, CustomID: 1}, v)
		draw("look-image-"+c.size, Theme{Accent: rgb(0xffe600), Background: BackgroundCustom, Custom: photo, CustomID: 2}, v)
	}
}
