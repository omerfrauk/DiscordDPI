# DiscordDPI

Discord'un masaüstü uygulamasını, engellendiği ağlarda DPI aşma yöntemiyle açan küçük bir Mac ve Windows uygulaması. Yalnızca Discord'un trafiğini yönlendirir; tarayıcın, oyunların ve diğer uygulamaların etkilenmez.

> **Deneme sürümü.** Mac sürümü şimdiye kadar tek bir Mac'te ve tek bir internet hattında denendi. Windows sürümü de Türkiye'deki engelli bir hatta tek bir bilgisayarda Discord'u açtı. Başka sağlayıcılarda **henüz denenmedi**.

## İndir ve kur

Önce [Discord](https://discord.com/download)'u kur, sonra [Sürümler](https://github.com/omerfrauk/DiscordDPI/releases) sayfasından sana uygun dosyayı indir. Dosyalar imzasız olduğu için iki sistem de ilk açılışta uyarı verir.

### Mac (macOS 13 veya üstü)

1. Zip dosyasını aç, DiscordDPI'ı Uygulamalar klasörüne taşı ve aç. macOS geliştiriciyi doğrulayamadığını söyler.
2. Uyarıyı kapat, **Sistem Ayarları → Gizlilik ve Güvenlik** bölümünde DiscordDPI için **Yine de Aç**'a bas.
3. Uygulamada **Discord'u Aç**'a bas.

### Windows (64 bit Windows 10 22H2 veya 11)

1. `DiscordDPI.exe` dosyasını aç. Kurulum gerekmez.
2. "Windows kişisel bilgisayarınızı korudu" uyarısı çıkarsa **Ek bilgi → Yine de çalıştır**'a bas.
3. **Discord'u Aç**'a bas. Windows yönetici izni isteyince **Evet**'i seç ve pencereyi açık bırak.

İzin, Discord'un güncelleyicisi için gerekir (ayrıntısı aşağıda). İzin vermezsen Discord güncelleme ekranında kalır.

Antivirüs programın dosyayı engellerse korumayı kapatma, [uyarıyı bize yaz](https://github.com/omerfrauk/DiscordDPI/issues/new/choose).

DiscordDPI açık kaldığı sürece Discord çalışır. Kapatırsan Discord'u da kapatması için onayını ister.

## Nasıl çalışır?

Bazı ağlar, bağlantının başında açık giden site adını (SNI) okuyup Discord'u engeller. DiscordDPI, bilgisayarında [ByeDPI](https://github.com/hufrea/byedpi)'yi çalıştırır ve Discord'u onun üzerinden bağlanacak şekilde açar. ByeDPI bu ilk paketi böler, böylece engelleme sistemi adı tanıyamaz.

Uygulama birkaç ayarı dener ve ağında çalışanı kendisi bulur.

Windows'ta Discord ile ByeDPI arasında küçük bir geçit de çalışır. Adresleri internet sağlayıcısının DNS'i yerine güvenli DNS'e (DoH) sorar ve ByeDPI'nin yoğunlukta reddettiği bağlantıları yeniden dener.

**Windows'ta güncelleyici:** Discord'un Windows güncelleyicisi 1.0.9273 sürümünden beri kendisine verilen proxy ayarını kullanmıyor. DiscordDPI bu yüzden açık olduğu sürece `hosts` dosyasına iki satır ekler: `updates.discord.com` ve `stable.dl2.discordapp.net`. Bu adresler bilgisayarının içinde ByeDPI'ye yönlenir. Satırlar, uygulama kapanınca veya çökünce silinir. Bilgisayar aniden kapanırsa kalabilir; uygulamayı yeniden açıp kapatmak temizler. Yönetici iznini yalnızca bu işi yapan küçük yardımcı süreç kullanır.

**VPN değildir.** IP adresini gizlemez, trafiğini şifrelemez ve başka siteleri açmaz.

## Gizlilik

- Hesap, sunucu, reklam ve kullanım takibi yok.
- ByeDPI yalnızca kendi bilgisayarından erişilebilir (`127.0.0.1`).
- Discord trafiğinin şifresi çözülmez.
- Ayar ararken Discord'un adresleri Cloudflare veya Google DNS'e sorulur. Windows'ta Discord'un kullanırken bağlandığı adresler de böyle sorulur.
- Windows'ta `%LOCALAPPDATA%\DiscordDPI\durum.txt` dosyası, Discord adreslerine kaç bağlantı kurulduğunu ve kaçının yanıt verdiğini tutar. Mesaj, hesap veya IP adresi içermez ve hiçbir yere gönderilmez.

## Bilinen sınırlar

- Discord'u Dock'tan veya masaüstünden açarsan engele takılır. DiscordDPI bunu fark eder ve yeniden başlatmayı önerir.
- Sesli sohbet ByeDPI'den geçmez. Denenen hatta çalıştı, ama sesi de engelleyen bir ağda çalışmayabilir.
- Windows sürümü Türkiye'deki engelli bir hatta Discord'u açtı ve GitHub'ın Windows bilgisayarında Discord 1.0.9275 ile giriş ekranına kadar test edildi. Mesaj ve ses için henüz sonuç yok.
- Discord'un yeni "Phoenix" Windows uygulamasıyla denenmedi.
- Intel Mac sürümü derlendi, ama gerçek bir Intel Mac'te denenmedi.

Denediysen [sonucunu yazman](https://github.com/omerfrauk/DiscordDPI/issues/new/choose) başka sağlayıcılarda çalışıp çalışmadığını anlamamıza yardım eder.

## Kaynaktan derleme

Go 1.27 gerekir. Betikler ByeDPI'nin sabitlenmiş sürümünü indirir.

Mac (Xcode da gerekir):

```bash
./scripts/build-macos-app.sh
```

Windows (Mac'te veya Git Bash'te çalışır):

```bash
./scripts/build-windows-app.sh
```

Testler:

```bash
swift test --package-path macos
```

```bash
cd probe && go test ./...
```

## Sorumluluk

Discord Inc. ile bağlantısı yoktur. Discord, Discord Inc.'in ticari markasıdır. Erişim engellerini aşmanın hukuki sonuçları bulunduğun yere göre değişebilir; kullanım sorumluluğu sana aittir.

## Lisans

[MIT](LICENSE). Paketin içindeki ByeDPI de MIT lisanslıdır, lisansı uygulamanın içinde yer alır.
