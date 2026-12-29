import sys
from PIL import Image, ImageDraw
S=1024
def draw(bg=True, scale=1.0):
    im=Image.new("RGBA",(S,S),(0,0,0,0)); d=ImageDraw.Draw(im)
    if bg: d.rounded_rectangle((32,32,S-32,S-32),210,fill="#0b6e6e")
    f=lambda x:(S/2+(x-S/2)*scale)
    r=lambda *a:[f(v) for v in a]
    w="#ffffff"; k=scale
    d.rounded_rectangle(r(170,300,560,590),36*k,outline=w,width=int(48*k))
    d.rectangle(r(330,590,400,680),fill=w); d.rounded_rectangle(r(255,665,475,715),20*k,fill=w)
    d.rounded_rectangle(r(630,300,850,715),44*k,outline=w,width=int(48*k))
    d.line(r(300,445,715,445),fill="#ffce6b",width=int(44*k))
    d.polygon(r(300,375,205+20,445,300,515),fill="#ffce6b"); d.polygon(r(710,375,795,445,710,515),fill="#ffce6b")
    return im
root=sys.argv[1]
i=draw(); i.resize((256,256),3).save(f"{root}/core/web/icon.png"); i.resize((256,256),3).save(f"{root}/core/winres/icon.png")
i.resize((192,192),3).save(f"{root}/android/res/drawable-xxxhdpi/icon.png")
draw(False,.62).resize((432,432),3).save(f"{root}/android/res/drawable-xxxhdpi/icon_fg.png")
