/* Build with host cc, -ffunction-sections -Wl,--gc-sections, and the
 * normal Microwindows include directory. Optionally pass an R161 demo. */
#include <assert.h>
#include <stdio.h>
#include <stdlib.h>
#include <stdint.h>
#ifndef NX_SOURCE
#define NX_SOURCE "backend-nx.c"
#endif
#include NX_SOURCE

static unsigned char display[HEIGHT][WIDTH];
static unsigned char expected[8000];
static unsigned pen;
static unsigned long bitmaps,pixels,flushes;
static GR_EVENT pending;

int frame_pump(void){return 1;}
void GrFlush(void){flushes++;}
void GrSetGCForeground(GR_GC_ID id,GR_COLOR color){
    (void)id;
    for(pen=0;pen<16 && palette[pen]!=color;pen++){}
    assert(pen<16);
}
void GrGetNextEventTimeout(GR_EVENT *e,GR_TIMEOUT t){
    (void)t;*e=pending;memset(&pending,0,sizeof(pending));
}
void GrBitmap(GR_DRAW_ID id,GR_GC_ID obj,GR_COORD x,GR_COORD y,
              GR_SIZE w,GR_SIZE h,GR_BITMAP *bits){
    int i,j;
    (void)obj;assert(id==win && w>0 && h>0 && x>=0 && y>=0);
    assert(x+w<=WIDTH && y+h<=HEIGHT && !(w%16));bitmaps++;
    for(j=0;j<h;j++)for(i=0;i<w;i++)
        if(bits[j*(w/16)+i/16] & (0x8000u>>(i%16))){
            display[y+j][x+i]=pen;pixels++;
        }
}
static void match(void){
    int i;
    for(i=0;i<8000;i++){
        assert(display[i/80][2*(i%80)]==expected[i]>>4);
        assert(display[i/80][2*(i%80)+1]==(expected[i]&15));
    }
}
static void zero_counts(void){bitmaps=pixels=flushes=0;}
static void result(const char *what){
    printf("%-13s bitmaps=%lu masked pixels=%lu flushes=%lu\n",what,bitmaps,pixels,flushes);
}
static void pop(void){events();stop_requested();}
static void check_expose(int x,int y,int w,int h){
    pending.type=GR_EVENT_TYPE_EXPOSURE;pending.exposure.wid=win;
    pending.exposure.x=x;pending.exposure.y=y;
    pending.exposure.width=w;pending.exposure.height=h;pop();
}
static unsigned u16(const unsigned char *p){return p[0]+256U*p[1];}
static uint32_t u32(const unsigned char *p){return u16(p)+65536UL*u16(p+2);}
static void demo(const char *path){
    unsigned char *buf;int i,n;long len;FILE *f=fopen(path,"rb");assert(f);
    fseek(f,0,SEEK_END);len=ftell(f);rewind(f);buf=malloc(len);assert(buf);
    assert(fread(buf,1,len,f)==(size_t)len);fclose(f);
    n=(int)u32(buf+12);have_frame=0;zero_counts();
    for(i=0;i<n;i++){
        unsigned at=0;const unsigned char *p=buf+u32(buf+24+i*4)+2,*packet=p;
        while(at<8000){unsigned cmd=u16(p),c=cmd&0x7fff;p+=2;
            assert(c && c<=8000-at);
            if(cmd&0x8000)memset(expected+at,*p++,c);
            else{memcpy(expected+at,p,c);p+=c;}at+=c;
        }
        assert(render_packet(packet));match();
    }
    result("movie");printf("%d frames matched packed reference\n",n);free(buf);
}
int main(int argc,char **argv){
    static const unsigned char blue[]={0x40,0x9f,0x11};
    /* First cell changes, remaining cells stay blue. */
    static const unsigned char change[]={1,0x80,0x22,0x3f,0x9f,0x11};
    int i;
    win=1;memset(display,255,sizeof(display));memset(expected,0x11,8000);
    assert(render_packet(blue));match();result("first");
    zero_counts();for(i=0;i<32;i++)assert(render_packet(blue));
    result("repeat x32");assert(!pixels && !bitmaps);
#ifndef BASELINE
    assert(!flushes);
#endif
    zero_counts();expected[0]=0x22;assert(render_packet(change));match();result("one cell");
#ifndef BASELINE
    assert(pixels==64 && bitmaps==2 && flushes==1);
#endif
    zero_counts();display[99][159]=255;check_expose(159,99,64,64);match();result("corner expose");
#ifndef BASELINE
    assert(pixels==64 && bitmaps==1 && flushes==1);
#endif
    zero_counts();pending.type=GR_EVENT_TYPE_KEY_DOWN;pending.keystroke.ch='a';pop();
    pop();match();assert(!pixels && !bitmaps && !flushes);
    if(argc==2)demo(argv[1]);
    zero_counts();pending.type=GR_EVENT_TYPE_KEY_DOWN;pending.keystroke.ch=MWKEY_ESCAPE;
    pop();assert(stopped && !bitmaps && !flushes);return 0;
}
