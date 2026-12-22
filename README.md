# DiscordDPI

Discord'un masaüstü uygulamasını, engellendiği ağlarda DPI aşma yöntemiyle açan küçük bir Mac uygulaması. Yalnızca Discord'un trafiğini yönlendirir; tarayıcın, oyunların ve diğer uygulamaların etkilenmez.

> **Deneme sürümü.** Şimdiye kadar tek bir Mac'te ve tek bir internet hattında denendi. Windows sürümü henüz yok.

## İndir ve kur

Gerekenler: macOS 13 veya üstü ve Uygulamalar klasöründe [Discord](https://discord.com/download).

1. [Sürümler](https://github.com/omerfrauk/DiscordDPI/releases) sayfasından zip dosyasını indir, aç ve DiscordDPI'ı Uygulamalar klasörüne taşı.
2. DiscordDPI'ı aç. Bu sürümde Apple imzası olmadığı için macOS geliştiriciyi doğrulayamadığını söyler.
3. Uyarıyı kapat, **Sistem Ayarları → Gizlilik ve Güvenlik** bölümünde DiscordDPI için **Yine de Aç**'a bas.
4. Uygulamada **Discord'u Aç**'a bas.

DiscordDPI açık kaldığı sürece Discord çalışır. Kapatırsan Discord'u da kapatması için onayını ister.

## Nasıl çalışır?

Bazı ağlar, bağlantının başında açık giden site adını (SNI) okuyup Discord'u engeller. DiscordDPI, bilgisayarında [ByeDPI](https://github.com/hufrea/byedpi)'yi çalıştırır ve Discord'u onun üzerinden bağlanacak şekilde açar. ByeDPI bu ilk paketi böler, böylece engelleme sistemi adı tanıyamaz.

Uygulama birkaç ayarı dener ve ağında çalışanı kendisi bulur.

**VPN değildir.** IP adresini gizlemez, trafiğini şifrelemez ve başka siteleri açmaz.

## Gizlilik

- Hesap, sunucu, reklam ve kullanım takibi yok.
- ByeDPI yalnızca kendi bilgisayarından erişilebilir (`127.0.0.1`).
- Discord trafiğinin şifresi çözülmez.
- Ayar ararken Discord'un adresleri Cloudflare veya Google DNS'e sorulur.

## Bilinen sınırlar

- Discord'u Dock'tan açarsan engele takılır. DiscordDPI bunu fark eder ve yeniden başlatmayı önerir.
- Sesli sohbet ByeDPI'den geçmez. Denenen hatta çalıştı, ama sesi de engelleyen bir ağda çalışmayabilir.
- Intel Mac sürümü derlendi, ama gerçek bir Intel Mac'te denenmedi.

Denediysen [sonucunu yazman](https://github.com/omerfrauk/DiscordDPI/issues/new/choose) başka sağlayıcılarda çalışıp çalışmadığını anlamamıza yardım eder.

## Kaynaktan derleme

Xcode ve Go 1.27 gerekir. Betik, ByeDPI'nin sabitlenmiş sürümünü indirip derler.

```bash
./scripts/build-macos-app.sh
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
