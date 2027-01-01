# openinit

[English](README.md) · فارسی

کلاینت OpenVPN و V2Ray برای لینوکس و ویندوز، با رابط گرافیکی فارسی و انگلیسی و خط فرمان.

- **OpenVPN و V2Ray**: فایل `.ovpn`، لینک تکی (VLESS و Reality، VMess، Trojan، Shadowsocks، Hysteria2، TUIC و…) و سابسکریپشن؛ همه‌ی قابلیت‌های پایین برای هر سه کار می‌کند
- **سرور HTTP و SOCKS5 دستی**: آدرس، پورت، نام کاربری و رمز را خودت وارد می‌کنی
- **سابسکریپشن**: به‌روزرسانی خودکار، انتخاب دستی سرور یا سریع‌ترین سرور، تست پینگ همه، نمایش حجم مصرفی و حجم و روز باقی‌مانده
- **حالت تانل**: کل ترافیک سیستم از VPN، همراه محافظ قطعی (kill switch) و جلوگیری از نشت DNS و IPv6
- **حالت پروکسی**: فقط یک پورت SOCKS5/HTTP محلی، بدون تغییر مسیر سیستم
- **هر دو با هم**: تانل و پورت پروکسی هم‌زمان؛ هاست پروکسی هم قابل تغییر است (مثلاً `0.0.0.0` برای استفاده‌ی دستگاه‌های دیگر شبکه)
- **اسپلیت تونل**: بر اساس برنامه، دامنه و کشور (سایت‌های ایرانی مستقیم یا از VPN)؛ تکی یا به‌صورت فهرست
- **هات‌اسپات**: اشتراک VPN با وای‌فای، همراه کد QR (در ویندوز آزمایشی)

## نصب

فایل‌ها در [صفحه‌ی ریلیزها](https://github.com/mamadinit/openinit/releases/latest) هستند.

**لینوکس** (دبیان ۱۳، اوبونتو ۲۵٫۰۴ یا تازه‌تر):

```bash
sudo apt install ./openinit_*_amd64.deb
```

حذف: `sudo apt remove openinit` (با `purge` کانفیگ‌ها هم پاک می‌شوند).

**ویندوز** (۱۰ یا ۱۱، ۶۴ بیتی، نسخه‌ی بتا): فایل `openinit-*-windows-x64-setup.exe` را اجرا کن. فایل نصب امضای دیجیتال ندارد؛ در هشدار SmartScreen روی «More info» و بعد «Run anyway» بزن. توضیح بیشتر: [docs/windows.md](docs/windows.md)

دکمه‌ی ضربدر پنجره برنامه را نمی‌بندد: در ویندوز کنار ساعت پنهانش می‌کند و در لینوکس کوچکش می‌کند. برای بستن کامل: «تنظیمات ← بستن کامل openinit».

## خط فرمان

```
openinit import my.ovpn            openinit connect
openinit sub add https://…          openinit add "vless://…"
openinit servers                   openinit test
openinit use auto                  openinit sub update
openinit status                    openinit disconnect
openinit mode proxy                openinit iran direct
openinit app direct add firefox    openinit domain vpn add example.com
openinit mode both                 openinit set proxy_host 0.0.0.0
openinit app direct add-list apps.txt
openinit domain direct add-list sites.txt
openinit add-proxy socks5 1.2.3.4:1080 --user ali --password …
openinit split listed              openinit hotspot on
openinit logs -f                   openinit help
```

## قانون‌ها به ترتیب اولویت

1. برنامه‌ای که در لیست «بدون VPN» است، همیشه مستقیم می‌رود.
2. دامنه‌هایی که خودت اضافه کرده‌ای (اگر دو قانون بخورد، دقیق‌تر برنده است).
3. سایت‌های ایرانی: `.ir`، چند دامنه‌ی معروف، و همه‌ی آدرس‌های IP ایران.
4. بقیه: VPN؛ یا در حالت «فقط موارد انتخابی»، مستقیم.

شبکه‌ی محلی (مودم، پرینتر) همیشه مستقیم است. قانون تازه روی اتصال‌های تازه اعمال می‌شود؛ صفحه‌ای که باز بوده را یک بار تازه کن.

## محدودیت‌ها

- اگر مرورگر DNS رمزگذاری‌شده‌ی خودش را داشته باشد، قانون دامنه دور می‌خورد و فقط قانون IP می‌ماند. در مرورگر «Secure DNS» را خاموش کن.
- سایت‌هایی که پشت یک CDN مشترک‌اند IP یکسان دارند؛ مستقیم کردن یکی ممکن است چند سایت دیگر را هم مستقیم کند.
- لینک و آدرس سابسکریپشن، کلید سرورت را در خودش دارد؛ مثل رمز با آن رفتار کن.
- سرورهای V2Ray فقط TCP و UDP را رد می‌کنند: `ping` از داخلشان کار نمی‌کند و UDP به تنظیم سرور بستگی دارد. کانفیگ کامل JSON پشتیبانی نمی‌شود.
- کانفیگ TAP پشتیبانی نمی‌شود. گزینه‌هایی از فایل که برنامه اجرا می‌کنند (`up`، `plugin` و…) عمداً کنار گذاشته می‌شوند.

## ارتباط با برنامه‌نویس

توسعه داده شده توسط **mamadinit**

- تلگرام: [@mamadinit](https://t.me/mamadinit)
- پروژه در گیت‌هاب: [github.com/mamadinit/openinit](https://github.com/mamadinit/openinit)

---

راهنمای کامل، معماری و روش ساخت به انگلیسی: [docs/usage.md](docs/usage.md)، [docs/architecture.md](docs/architecture.md)، [CONTRIBUTING.md](CONTRIBUTING.md)
