# The Google Play listing's graphics from the app icon (docs/mobile.md
# "Google Play"): icon.png 512x512 and feature-graphic.png 1024x500.
#   pwsh mobile/store/make-graphics.ps1
Add-Type -AssemblyName System.Drawing
$here = $PSScriptRoot
$src = [System.Drawing.Image]::FromFile((Resolve-Path "$here/../../packaging/icons/longarm-app.png"))

function Save($bmp, $name) {
    $bmp.Save("$here/$name", [System.Drawing.Imaging.ImageFormat]::Png)
    $bmp.Dispose()
}
function Canvas($w, $h) {
    $b = New-Object System.Drawing.Bitmap $w, $h, ([System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
    $g = [System.Drawing.Graphics]::FromImage($b)
    $g.InterpolationMode = 'HighQualityBicubic'; $g.SmoothingMode = 'AntiAlias'
    $g.TextRenderingHint = 'AntiAliasGridFit'; $g.CompositingQuality = 'HighQuality'
    return $b, $g
}

# icon: 512x512, the full square (Play rounds the corners itself)
$b, $g = Canvas 512 512
$g.DrawImage($src, 0, 0, 512, 512)
$g.Dispose(); Save $b 'icon.png'

# feature graphic: 1024x500, the icon's blue to violet, the icon and the name
$b, $g = Canvas 1024 500
$rect = New-Object System.Drawing.Rectangle 0, 0, 1024, 500
$bg = New-Object System.Drawing.Drawing2D.LinearGradientBrush $rect, ([System.Drawing.Color]::FromArgb(255, 30, 110, 245)), ([System.Drawing.Color]::FromArgb(255, 88, 50, 235)), 20.0
$g.FillRectangle($bg, $rect)
# the icon with rounded corners, as a launcher shows it
$p = New-Object System.Drawing.Drawing2D.GraphicsPath
$x, $y, $s, $r = 60, 50, 400, 88
$p.AddArc($x, $y, $r, $r, 180, 90); $p.AddArc($x + $s - $r, $y, $r, $r, 270, 90)
$p.AddArc($x + $s - $r, $y + $s - $r, $r, $r, 0, 90); $p.AddArc($x, $y + $s - $r, $r, $r, 90, 90)
$p.CloseFigure()
$g.SetClip($p)
$g.DrawImage($src, $x, $y, $s, $s)
$g.ResetClip()
$white = [System.Drawing.Brushes]::White
$soft = New-Object System.Drawing.SolidBrush ([System.Drawing.Color]::FromArgb(225, 255, 255, 255))
$title = New-Object System.Drawing.Font 'Segoe UI Semibold', 66, ([System.Drawing.FontStyle]::Regular), ([System.Drawing.GraphicsUnit]::Pixel)
$line = New-Object System.Drawing.Font 'Segoe UI', 30, ([System.Drawing.FontStyle]::Regular), ([System.Drawing.GraphicsUnit]::Pixel)
$g.DrawString('Longarm', $title, $white, 500, 140)
$g.DrawString("Your computers' terminals", $line, $soft, 506, 248)
$g.DrawString('and desktops, on your phone', $line, $soft, 506, 290)
$g.Dispose(); Save $b 'feature-graphic.png'
$src.Dispose()
Get-ChildItem $here -Filter *.png | ForEach-Object { "$($_.Name) $($_.Length) bytes" }
