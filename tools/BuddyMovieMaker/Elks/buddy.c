/* Native ELKS WZR1/R161 player. First-party DOS run/fill format unchanged.
 * GPL-3.0. The only platform dependencies are in backend.c. */
#include "backend.h"
#include "sound.h"
#ifdef BUDDY_MEDIA
#include "reelhttp.h"
static int network_movie;
static unsigned long network_pos;
#endif
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <fcntl.h>
#include <errno.h>
#include <sys/stat.h>

typedef unsigned char U8;
typedef unsigned long U32;
static U8 *packet;
static U32 *offsets,frames,duration,rendered,last=0xffffffffUL;
static unsigned fps,max_packet;
static int cached;
static U32 preload_ms,startup_ms,cache_bytes,cache_copy_bytes,owned_start;
static int file=-1;
static U32 pcm_offset, last_display, max_display_gap, opened_ms;
static U32 start,elapsed,read_ms,check_ms,draw_ms,max_read,max_poll,poll_at,video_bytes;
static const char *error="",*reason="Complete";
static inline unsigned word(const U8 *p) {return p[0]|((unsigned)p[1]<<8);}
static inline U32 dword(const U8 *p) {return (U32)word(p)|((U32)word(p+2)<<16);}
int frame_pump(void)
{
    U32 now=clock_ms(),gap=now-poll_at;
    if(poll_at&&gap>max_poll)max_poll=gap;
    poll_at=now;return !stop_requested();
}
static int exact(void *data,unsigned count)
{
    U8 *p=data;unsigned n;int got;
    while(count){
        n=count;if(n>4096)n=4096;
#ifdef BUDDY_MEDIA
        if(network_movie)got=reel_http_read(file,p,n,frame_pump);
        else
#endif
        got=read(file,p,n);
        if(got<0&&errno==EINTR&&!stop_requested())continue;
        if(got<=0)return 0;
        p+=got;count-=got;
#ifdef BUDDY_MEDIA
        if(network_movie)network_pos+=(U32)got;
#endif
        if(!frame_pump())return 0;
    }
    return 1;
}
static int open_movie(const char *path)
{
    U8 h[24];U32 head,size,i,span,video_end;struct stat st;unsigned bytes;
    int embedded;
#ifdef BUDDY_MEDIA
    network_movie=!strncmp(path,"http://",7);
    network_pos=0;
    if(network_movie){
        file=reel_http_open(path,0,&size);
        if(file<0){error="cannot open HTTP movie from elksTV";return 0;}
    }else
#endif
    {
        file=open(path,O_RDONLY);
        if(file<0){error="cannot open movie";return 0;}
        if(fstat(file,&st)<0||!S_ISREG(st.st_mode)||st.st_size<0){error="invalid movie file";return 0;}
        size=(U32)st.st_size;
    }
    if(!exact(h,24)||word(h+4)!=160||word(h+6)!=100){error="not a 160x100 WZR1/R161 movie";return 0;}
    embedded=!memcmp(h,"R161",4);
    if(!embedded&&memcmp(h,"WZR1",4)){error="not a 160x100 WZR1/R161 movie";return 0;}
    fps=word(h+8);frames=dword(h+12);duration=dword(h+16);
    if((fps!=2&&fps!=4&&fps!=8&&fps!=16)||!frames||frames>9600UL||
       !duration||duration>600000UL||duration>frames*1000UL/fps||
       duration<=(frames-1)*1000UL/fps){error="invalid movie timing";return 0;}
    head=(24UL+(frames+1)*4+511UL)&~511UL;
    if(word(h+10)!=head||dword(h+20)!=16384UL){error="invalid index header";return 0;}
    video_end=size;
    if(embedded){
        /* R161 uses the same video index; its last offset is also the
         * start of raw 8 kHz mono PCM. Subtraction cannot wrap. */
        span=duration*SOUND_SAMPLES_PER_MS;
        if(span>=size){error="invalid embedded PCM length";return 0;}
        pcm_offset=video_end=size-span;
    }
    bytes=(unsigned)((frames+1)*4);
    offsets=malloc(bytes);
    if(!offsets){error="not enough memory for frame index";return 0;}
    if(!exact(offsets,bytes)||offsets[0]!=head||offsets[frames]!=video_end||(video_end&511UL)){error="invalid frame index";return 0;}
    for(i=0;i<frames;i++){
        span=offsets[i+1]-offsets[i];
        if((offsets[i]&511UL)||offsets[i+1]<=offsets[i]||span>16384UL){error="invalid frame bounds";return 0;}
        if(span>max_packet)max_packet=(unsigned)span;
    }
    packet=malloc(max_packet);
    if(!packet){error="not enough memory for frame packet";return 0;}
    return 1;
}
/* Explicit -p only: short movies up to 60K of frame data. The original
 * format, validation, playback clock, and streaming default are unchanged.
 * Report this up-front I/O separately; do not present it as free throughput. */
static int preload_movie(void)
{
    U32 bytes=offsets[frames]-offsets[0],t=clock_ms(),off,read_at,spent;
    unsigned n;
    if(bytes>61440UL){error="-p movie data exceeds 60K cache limit";return 0;}
    if(!movie_cache_open((unsigned)bytes)){error="not enough memory for -p cache";return 0;}
    if(lseek(file,(long)offsets[0],SEEK_SET)!=(long)offsets[0]){error="preload seek failed";return 0;}
    for(off=0;off<bytes;off+=n){
        n=(unsigned)(bytes-off);if(n>max_packet)n=max_packet;if(n>4096)n=4096;
        read_at=clock_ms();
        if(!exact(packet,n)){error="preload read failed";return 0;}
        spent=clock_ms()-read_at;if(spent>max_read)max_read=spent;
        movie_cache_put((unsigned)off,packet,n);video_bytes+=n;
        if(!frame_pump())return 0;
    }
    cache_bytes=bytes;cached=1;preload_ms=clock_ms()-t;return 1;
}
/* Decode and disk I/O are intentionally separate for the first-frame
 * diagnostic. Normal playback still reads the same validated packets. */
static int seek_frame(U32 position)
{
#ifdef BUDDY_MEDIA
    if(network_movie){
        if(network_pos>position)return 0;
        while(network_pos<position){
            U32 remaining=position-network_pos;
            unsigned chunk=remaining>max_packet?max_packet:(unsigned)remaining;
            if(!exact(packet,chunk))return 0;
            video_bytes+=chunk;
        }
        return 1;
    }
#endif
    return lseek(file,(long)position,SEEK_SET)==(long)position;
}
static int read_frame(U32 frame)
{
    unsigned n=(unsigned)(offsets[frame+1]-offsets[frame]);
    unsigned off,chunk;
    U32 t=clock_ms(),spent;
    if(cached){
        for(off=0;off<n;off+=chunk){
            chunk=n-off;if(chunk>4096)chunk=4096;
            movie_cache_get(packet+off,(unsigned)(offsets[frame]-offsets[0])+off,chunk);
            cache_copy_bytes+=chunk;
            if(!frame_pump())return 0;
        }
    }else{
        if(!seek_frame(offsets[frame])||!exact(packet,n)){
            error="frame read failed";return 0;
        }
        video_bytes+=n;
    }
    spent=clock_ms()-t;read_ms+=spent;if(!cached&&spent>max_read)max_read=spent;
    return 1;
}
static int check_frame(U32 frame)
{
    unsigned n=(unsigned)(offsets[frame+1]-offsets[frame]),len=word(packet);
    U32 t=clock_ms();
    if(!len||len>n-2||!validate_packet(packet+2,len)){error="invalid run packet";return 0;}
    check_ms+=clock_ms()-t;return 1;
}
static int draw_frame(U32 frame,int opening)
{
    U32 t;
    if(!read_frame(frame))return 0;
    if(!opening&&clock_ms()-start>=duration)return 1;
    if(!check_frame(frame))return 0;
    t=clock_ms();
    if(!render_packet(packet+2))return 0;
    {
        U32 displayed=clock_ms(),gap=displayed-last_display;
        draw_ms+=displayed-t;
        if(rendered&&gap>max_display_gap)max_display_gap=gap;
        last_display=displayed;
    }
    last=frame;rendered++;return 1;
}
#ifdef BUDDY_MEDIA
/* These three startup probes never open the DSP or write to the movie.
 * R runs without Nano-X; G runs without any movie. F renders the real
 * validated packet, but closes the file before connecting to Nano-X. */
static int startup_probe(char mode,const char *path)
{
    static U8 bars[16*3];
    const U8 *cmd=bars;
    unsigned i;
    int ok=0,opened=0;
    U32 until;
    if(mode!='G'){
        puts("Reading movie index and first frame...");fflush(stdout);
        if(!open_movie(path)||!read_frame(0)||!check_frame(0))goto out;
        close(file);file=-1;cmd=packet+2;
        printf("READ PASS: %lu frame bytes, movie closed.\n",video_bytes);
        fflush(stdout);
        if(mode=='R'){ok=1;goto out;}
    }else{
        for(i=0;i<16;i++){
            /* 500 packed pixel pairs per color, 8000 pairs in total. */
            bars[i*3]=0xf4;bars[i*3+1]=0x81;bars[i*3+2]=(U8)(i*17);
        }
    }
    puts("Opening Nano-X window...");fflush(stdout);
    if(!screen_open()){error=screen_error;goto out;}
    opened=1;
    puts("Submitting first frame...");fflush(stdout);
    if(!render_packet(cmd)||!screen_probe_ack()){error="first draw not acknowledged";goto out;}
    puts("DRAW PASS: Nano-X replied after the bitmap requests.");fflush(stdout);
    /* Keep the result visible briefly, including after exposures. */
    until=clock_ms()+5000UL;
    while((long)(clock_ms()-until)<0&&!stop_requested())usleep(20000UL);
    ok=1;
out:
    if(opened)screen_close();
    if(file>=0){close(file);file=-1;}
    free(offsets);free(packet);
    if(!ok)fprintf(stderr,"PROBE FAIL: %s\n",error);
    return !ok;
}
#endif
int main(int argc,char **argv)
{
    const char *path,*shot=0;U32 now,target;
    int result=1,owned=0,hold=0,held=0,preload=0,arg=1,timing_started=0,movie_opened;
#ifdef BUDDY_MEDIA
    const char *sound=0,*sound_error;
    U32 startup,sound_offset=0;
    int sound_result,mute=0;
    if(argc==2&&!strcmp(argv[1],"-G"))return startup_probe('G',0);
    if(argc==3&&(!strcmp(argv[1],"-R")||!strcmp(argv[1],"-F")))
        return startup_probe(argv[1][1],argv[2]);
#endif
    for(;arg<argc&&argv[arg][0]=='-';arg++){
        if(!strcmp(argv[arg],"-h"))hold=1;
        else if(!strcmp(argv[arg],"-p"))preload=1;
#ifdef BUDDY_MEDIA
        else if(!strcmp(argv[arg],"-a")&&arg+1<argc)sound=argv[++arg];
        else if(!strcmp(argv[arg],"-m"))mute=1;
#endif
        else if(!strcmp(argv[arg],"-s")&&arg+1<argc)shot=argv[++arg];
        else break;
    }
    if(arg+1!=argc||argv[arg][0]=='-'
#ifdef BUDDY_MEDIA
       ||(mute&&sound)
#endif
    ){
#ifdef BUDDY_MEDIA
        fprintf(stderr,"usage: %s [-p] [-h] [-s snapshot] [-m | -a sound.pcm] movie\n",argv[0]);
#else
        fprintf(stderr,"usage: %s [-p] [-h] [-s snapshot] movie\n",argv[0]);
#endif
        fprintf(stderr,"-p caches at most 60K; startup time is reported separately.\n");return 1;
    }
    path=argv[arg];
    opened_ms=clock_ms();
    movie_opened=open_movie(path);
    opened_ms=clock_ms()-opened_ms;
    if(!movie_opened)goto done;
#ifdef BUDDY_MEDIA
    if(network_movie&&preload){error="-p is for local movies only";goto done;}
    if(!sound&&!mute&&pcm_offset){sound=path;sound_offset=pcm_offset;}
    if(sound){
        sound_error=sound_open(sound,duration,file,sound_offset);
        if(sound_error){error=sound_error;goto done;}
    }
#endif
    if(!screen_open()){error=screen_error;goto done;}
    owned=1;max_poll=0;owned_start=poll_at=clock_ms();
    if(preload&&!preload_movie())goto done;
    if(!draw_frame(0,1))goto done;
    start=clock_ms();
#ifdef BUDDY_MEDIA
    if(sound){
        startup=start;
        if(!sound_start()){error="Sound Blaster did not start";goto done;}
        while(!(sound_result=sound_epoch(&start))){
            if(!frame_pump())goto done;
            if(clock_ms()-startup>=2000UL){error="Sound Blaster did not start";goto done;}
            usleep(10000UL);
        }
        if(sound_result<0){error="Sound Blaster did not start";goto done;}
    }
#endif
    poll_at=start;timing_started=1;startup_ms=start-owned_start;
    for(;;){
        now=clock_ms()-start;
        if(!frame_pump()){reason="Stopped";result=0;break;}
        if(now>=duration){result=0;break;}
        target=now*fps/1000UL;if(target>=frames)target=frames-1;
        if(target!=last){if(!draw_frame(target,0))break;}
        else usleep(10000UL);
    }
    elapsed=clock_ms()-start;
    if(!result&&hold&&!stop_requested()){
        held=1;write(1,"BUDDY_HOLD\n",11);
        while(!stop_requested()){
#ifdef BUDDY_MEDIA
            if(sound && sound_poll()<0){error="Sound Blaster playback failed or underrun";result=1;break;}
#endif
            usleep(10000UL);
        }
    }
done:
    if(owned&&!timing_started)startup_ms=clock_ms()-owned_start;
    if(stop_requested()&&!held){reason="Stopped";error="";result=0;}
    if(owned&&!snapshot(shot)){error="snapshot write failed";result=1;}
#ifdef BUDDY_MEDIA
    {
        int cancel=result || !timing_started || stop_requested();
        screen_close();
        if(sound && !sound_finish(cancel)){error="Sound Blaster playback failed or underrun";result=1;}
    }
#else
    screen_close();
#endif
    if(!movie_cache_close()){error="movie cache release failed";result=1;}
    if(result)reason="Error";
    printf("status=%s error=%s held_after_timing=%d\n",reason,*error?error:"none",held);
    printf("frames=%lu/%lu last=%lu unshown=%lu\n",rendered,frames,last,frames-rendered);
    printf("duration_ms=%lu elapsed_ms=%lu opening_before_clock=1\n",duration,elapsed);
    printf("cached=%d cache_bytes=%lu preload_ms=%lu startup_ms=%lu\n",cached,cache_bytes,preload_ms,startup_ms);
    printf("cache_copy_bytes=%lu active_ms=%lu\n",cache_copy_bytes,startup_ms+elapsed);
    printf("fps=%u video_bytes_read=%lu\n",fps,video_bytes);
#ifdef BUDDY_MEDIA
    printf("audio=%s\n",sound?(sound_offset?"embedded":"sidecar"):"off");
    printf("input=%s\n",network_movie?"http":"file");
#endif
    printf("read_ms=%lu validate_ms=%lu draw_ms=%lu\n",read_ms,check_ms,draw_ms);
    printf("open_ms=%lu max_display_gap_ms=%lu\n",opened_ms,max_display_gap);
    printf("max_read_ms=%lu max_service_gap_ms=%lu\n",max_read,max_poll);
#ifndef BUDDY_NANOX
    printf("mode=%u restored=%u release_error=%d\n",screen_info.old_mode,screen_info.restored_mode,screen_info.release_error);
    printf("installed_mode=%u bios_kb=%u viewport_word=%u\n",screen_info.installed_mode,screen_info.bios_kb,screen_info.viewport_word);
    printf("rows=%u installed=%u restored=%u scanline=%u\n",screen_info.old_rows,screen_info.installed_rows,screen_info.restored_rows,screen_info.installed_scanline);
#endif
    if(file>=0)close(file);
    free(offsets);free(packet);
#ifdef REEL16_VGA_WIDE
    printf("wide_vga=%d\n",screen_info.wide_vga);
#endif
    return result||screen_info.release_error;
}
