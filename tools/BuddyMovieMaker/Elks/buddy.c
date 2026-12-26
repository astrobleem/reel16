/* Native ELKS WZR1/R161 player. First-party DOS run/fill format unchanged.
 * GPL-3.0. The only platform dependencies are in backend.c. */
#include "backend.h"
#include "sound.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <fcntl.h>
#include <errno.h>
#include <sys/stat.h>

typedef unsigned char U8;
typedef unsigned long U32;
#define MAX_FRAMES 9600UL
#define INDEX_PAGE_FRAMES 128U
/* Valid packets occupy 1..32 whole 512-byte sectors. Store sector counts
 * minus one in five bits: 9,600 frames need 6,000 bytes, not 38,404.
 * Page anchors and one decoded page retain exact random-access offsets
 * without rereading a mutable index or allocating another far segment. */
static U8 *packet,*index_spans;
static U32 index_anchors[(MAX_FRAMES+INDEX_PAGE_FRAMES-1)/INDEX_PAGE_FRAMES];
static U32 index_page[INDEX_PAGE_FRAMES+1];
static unsigned index_active=(unsigned)-1;
static U32 first_offset,last_offset;
static U32 frames,duration,rendered,last=0xffffffffUL;
static unsigned fps,max_packet;
static int cached;
static int snapshot_ready;
#ifdef BUDDY_NANOX
static struct stat snapshot_pcm;
static int snapshot_pcm_known;
#endif
static U32 preload_ms,startup_ms,cache_bytes,cache_copy_bytes,owned_start;
static int file=-1;
/* Stream complete small frames into the existing packet allocation.
 * A valid window is never shared with the PCM worker or -p cache. */
static U32 stream_start;
static unsigned stream_size;
static U32 pcm_offset;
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
        got=read(file,p,n);
        if(got<0&&errno==EINTR&&!stop_requested())continue;
        if(got<=0)return 0;
        p+=got;count-=got;
        if(!frame_pump())return 0;
    }
    return 1;
}
static void put_span(unsigned frame,unsigned sectors)
{
    unsigned bit=frame*5U,byte=bit>>3,shift=bit&7U,value=sectors-1U;
    index_spans[byte]|=(U8)(value<<shift);
    if(shift>3U)index_spans[byte+1]|=(U8)(value>>(8U-shift));
}
static unsigned get_span(unsigned frame)
{
    unsigned bit=frame*5U,byte=bit>>3,shift=bit&7U;
    unsigned value=(unsigned)index_spans[byte]>>shift;
    if(shift>3U)value|=(unsigned)index_spans[byte+1]<<(8U-shift);
    return (value&31U)+1U;
}
/* Sequentially validate the entire on-disk index before display or sound.
 * Reuse the decode page as the 512-byte input window during admission. */
static int open_index(U32 first,U32 end)
{
    U32 i=0,prev,next,span,remain;
    unsigned n,j,bytes=(unsigned)((frames*5UL+7UL)>>3);
    if(end<=first||(end&511UL)){
        error="invalid frame index";return 0;
    }
    index_spans=malloc(bytes);
    if(!index_spans){error="not enough memory for frame index";return 0;}
    memset(index_spans,0,bytes);
    if(!exact(&prev,4)||prev!=first){error="invalid frame index";return 0;}
    while(i<frames){
        remain=frames-i;
        n=(unsigned)(remain>INDEX_PAGE_FRAMES?INDEX_PAGE_FRAMES:remain);
        index_anchors[(unsigned)(i/INDEX_PAGE_FRAMES)]=prev;
        if(!exact(index_page,n*4U)){error="invalid frame index";return 0;}
        for(j=0;j<n;j++,i++){
            next=index_page[j];
            if(next<=prev||next>end||(next&511UL)){
                error="invalid frame bounds";return 0;
            }
            span=next-prev;
            if(span>16384UL){error="invalid frame bounds";return 0;}
            if(span>max_packet)max_packet=(unsigned)span;
            put_span((unsigned)i,(unsigned)(span>>9));
            prev=next;
        }
    }
    if(prev!=end){error="invalid frame index";return 0;}
    first_offset=first;last_offset=end;index_active=(unsigned)-1;
    return 1;
}
/* Lookups are O(1) within a page, including playback jumps; only a page
 * transition decodes up to 128 sector counts. All offsets derive from the
 * originally validated index, never from a second disk read. */
static U32 frame_bounds(U32 frame,unsigned *length)
{
    unsigned page=(unsigned)(frame/INDEX_PAGE_FRAMES);
    unsigned slot=(unsigned)(frame%INDEX_PAGE_FRAMES);
    if(index_active!=page){
        U32 base=(U32)page*INDEX_PAGE_FRAMES,remain=frames-base;
        unsigned j,n=(unsigned)(remain>INDEX_PAGE_FRAMES?INDEX_PAGE_FRAMES:remain);
        index_page[0]=index_anchors[page];
        for(j=0;j<n;j++)
            index_page[j+1]=index_page[j]+((U32)get_span((unsigned)(base+j))<<9);
        index_active=page;
    }
    *length=(unsigned)(index_page[slot+1]-index_page[slot]);
    return index_page[slot];
}
static int open_movie(const char *path,U32 expected)
{
    U8 h[24];U32 head,size,span,video_end;struct stat st;
    int embedded;
    stream_size=0;
    file=open(path,O_RDONLY);
    if(file<0){error="cannot open movie";return 0;}
    if(fstat(file,&st)<0||!S_ISREG(st.st_mode)||st.st_size<0){error="not a regular movie file";return 0;}
    size=(U32)st.st_size;
    if(expected&&size!=expected){error="file length differs from expected download size";return 0;}
    if(!exact(h,24)||word(h+4)!=160||word(h+6)!=100){error="not a 160x100 WZR1/R161 movie";return 0;}
    embedded=!memcmp(h,"R161",4);
    if(expected&&!embedded){error="download is not a Reel16 R161 movie";return 0;}
    if(!embedded&&memcmp(h,"WZR1",4)){error="not a 160x100 WZR1/R161 movie";return 0;}
    fps=word(h+8);frames=dword(h+12);duration=dword(h+16);
    if((fps!=2&&fps!=4&&fps!=8&&fps!=16)||!frames||frames>MAX_FRAMES||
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
    if(!open_index(head,video_end))return 0;
    packet=malloc(max_packet);
    if(!packet){error="not enough memory for frame packet";return 0;}
    return 1;
}
/* An optional snapshot must never truncate either input by accident.
 * Check the named destination before playback and again before writing.
 * A different existing regular snapshot may still be replaced. */
static int snapshot_destination(const char *path)
{
    struct stat dst,src;
    if(!path)return 1;
    if(stat(path,&dst)<0){
        if(errno==ENOENT)return 1;
        error="cannot inspect snapshot destination";return 0;
    }
    if(!S_ISREG(dst.st_mode)){
        error="snapshot destination is not a regular file";return 0;
    }
    if(fstat(file,&src)<0){error="cannot inspect movie input";return 0;}
    if(dst.st_dev==src.st_dev && dst.st_ino==src.st_ino){
        error="snapshot aliases movie input";return 0;
    }
#ifdef BUDDY_NANOX
    if(snapshot_pcm_known && dst.st_dev==snapshot_pcm.st_dev &&
       dst.st_ino==snapshot_pcm.st_ino){
        error="snapshot aliases PCM input";return 0;
    }
#endif
    return 1;
}
static int valid_frame(const U8 *data,unsigned n)
{
    unsigned len=word(data);
    if(!len||len>n-2||!validate_packet(data+2,len)){error="invalid run packet";return 0;}
    return 1;
}
/* Download checking is read-only. Walk every packet, even those playback
 * might skip, then read the complete PCM tail without opening a device. */
static int verify_download(const char *count,const char *path)
{
    U32 expected=0,i,left,pos;unsigned digit,n;int ok=0;
    for(;*count;count++){
        if(*count<'0'||*count>'9')break;
        digit=(unsigned)(*count-'0');
        if(expected>(0x7fffffffUL-digit)/10UL)break;
        expected=expected*10UL+digit;
    }
    if(*count||!expected){error="expected a positive decimal file length";goto done;}
    if(!open_movie(path,expected))goto done;
    pos=first_offset;
    if(lseek(file,(long)pos,SEEK_SET)!=(long)pos){error="frame seek failed";goto done;}
    for(i=0;i<frames;i++){
        if(frame_bounds(i,&n)!=pos){error="invalid decoded frame index";goto done;}
        if(!exact(packet,n)){error="frame read failed";goto done;}
        if(!valid_frame(packet,n))goto done;
        pos+=n;
    }
    if(pos!=last_offset){error="invalid decoded frame index";goto done;}
    for(left=duration*SOUND_SAMPLES_PER_MS;left;left-=n){
        n=(unsigned)(left>max_packet?max_packet:left);
        if(!exact(packet,n)){error="embedded PCM read failed";goto done;}
    }
    ok=1;
done:
    if(file>=0&&close(file)<0){ok=0;error="movie close failed";}
    free(index_spans);free(packet);
    if(ok)printf("Verified Reel16 download: %lu bytes, %lu frames.\n",expected,frames);
    else fprintf(stderr,"Incomplete or invalid Reel16 download: %s.\n",error);
    return !ok;
}
/* Explicit -p only: short movies up to 60K of frame data. The original
 * format, validation, playback clock, and streaming default are unchanged.
 * Report this up-front I/O separately; do not present it as free throughput. */
static int preload_movie(void)
{
    U32 bytes=last_offset-first_offset,t=clock_ms(),off,read_at,spent;
    unsigned n;
    if(!movie_cache_open((unsigned)bytes)){error="not enough memory for -p cache";return 0;}
    if(lseek(file,(long)first_offset,SEEK_SET)!=(long)first_offset){error="preload seek failed";return 0;}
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
/* Read no more than a normal exact() chunk ahead; use only whole
 * admitted packets, never the embedded PCM tail. When playback jumps,
 * fetch the requested frame only. A window hit still pumps events. */
static const U8 *stream_frame(U32 frame,U32 pos,unsigned n)
{
    U32 delta;
    unsigned fetch=n,cap=max_packet,next,i;
    if(stream_size && pos>=stream_start){
        delta=pos-stream_start;
        if(delta<stream_size && n<=stream_size-(unsigned)delta){
            if(!frame_pump())return 0;
            return packet+(unsigned)delta;
        }
    }
    stream_size=0;
    if(cap>4096U)cap=4096U;
    if(last!=0xffffffffUL && frame==last+1UL && n<cap){
        for(i=(unsigned)frame+1U;i<(unsigned)frames;i++){
            next=get_span(i)<<9;
            if(next>cap-fetch)break;
            fetch+=next;
        }
    }
    if(lseek(file,(long)pos,SEEK_SET)!=(long)pos||!exact(packet,fetch)){
        error="frame read failed";return 0;
    }
    video_bytes+=fetch;
    stream_start=pos;stream_size=fetch;
    return packet;
}
static int draw_frame(U32 frame,int opening)
{
    unsigned n,off,chunk;
    U32 pos=frame_bounds(frame,&n),t=clock_ms(),spent;
    const U8 *data=packet;
    if(cached){
        for(off=0;off<n;off+=chunk){
            chunk=n-off;if(chunk>4096)chunk=4096;
            movie_cache_get(packet+off,(unsigned)(pos-first_offset)+off,chunk);
            cache_copy_bytes+=chunk;
            if(!frame_pump())return 0;
        }
    }else{
        data=stream_frame(frame,pos,n);
        if(!data)return 0;
    }
    spent=clock_ms()-t;read_ms+=spent;if(!cached&&spent>max_read)max_read=spent;
    if(!opening&&clock_ms()-start>=duration)return 1;
    t=clock_ms();if(!valid_frame(data,n))return 0;
    check_ms+=clock_ms()-t;t=clock_ms();
    /* An interrupted decoder can have changed only part of its image.
     * Do not label that image with the last fully delivered frame. */
    snapshot_ready=0;
    if(!render_packet(data+2))return 0;
    snapshot_ready=1;
    draw_ms+=clock_ms()-t;
    last=frame;rendered++;return 1;
}
int main(int argc,char **argv)
{
    const char *path,*shot=0;U32 now,target;
    int result=1,owned=0,hold=0,held=0,preload=0,arg=1,timing_started=0,overrun=0;
#ifdef BUDDY_NANOX
    const char *sound=0,*sound_error;
    U32 startup,sound_offset=0,sound_next=0;
    int sound_result,mute=0;
#endif
    if(argc>1&&!strcmp(argv[1],"-v")){
        if(argc==4)return verify_download(argv[2],argv[3]);
        fprintf(stderr,"usage: %s -v expected-bytes movie.r16\n",argv[0]);return 1;
    }
    for(;arg<argc&&argv[arg][0]=='-';arg++){
        if(!strcmp(argv[arg],"-h"))hold=1;
        else if(!strcmp(argv[arg],"-p"))preload=1;
#ifdef BUDDY_NANOX
        else if(!strcmp(argv[arg],"-a")&&arg+1<argc)sound=argv[++arg];
        else if(!strcmp(argv[arg],"-m"))mute=1;
#endif
        else if(!strcmp(argv[arg],"-s")&&arg+1<argc)shot=argv[++arg];
        else break;
    }
    if(arg+1!=argc||argv[arg][0]=='-'
#ifdef BUDDY_NANOX
       ||(mute&&sound)
#endif
    ){
#ifdef BUDDY_NANOX
        fprintf(stderr,"usage: %s [-p] [-h] [-s snapshot] [-m | -a sound.pcm] movie\n",argv[0]);
#else
        fprintf(stderr,"usage: %s [-p] [-h] [-s snapshot] movie\n",argv[0]);
#endif
        fprintf(stderr,"-p caches at most 60K; startup time is reported separately.\n");
        fprintf(stderr,"-h holds the final frame after complete playback only.\n");
        fprintf(stderr,"-v expected-bytes movie.r16 checks a download without playing it.\n");return 1;
    }
    path=argv[arg];
    if(!open_movie(path,0))goto done;
    /* This admitted video byte count is known before opening sound or
     * the display. Do not start a server for an impossible cache request. */
    if(preload&&last_offset-first_offset>61440UL){
        error="-p movie data exceeds 60K cache limit";goto done;
    }
#ifdef BUDDY_NANOX
    if(!sound&&!mute&&pcm_offset){sound=path;sound_offset=pcm_offset;}
    if(shot&&sound&&!sound_offset){
        if(stat(sound,&snapshot_pcm)<0){error="cannot inspect PCM input";goto done;}
        snapshot_pcm_known=1;
    }
#endif
    if(!snapshot_destination(shot))goto done;
#ifdef BUDDY_NANOX
    if(sound){
        sound_error=sound_open(sound,duration,file,sound_offset,index_spans,packet);
        if(sound_error){error=sound_error;goto done;}
    }
#endif
    if(!screen_open()){error=screen_error;goto done;}
    owned=1;max_poll=0;owned_start=poll_at=clock_ms();
    if(preload&&!preload_movie())goto done;
    if(!draw_frame(0,1))goto done;
    start=clock_ms();
#ifdef BUDDY_NANOX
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
#ifdef BUDDY_NANOX
        /* Observe a failed worker during normal playback, not just after
         * the entire movie or in -h. WNOHANG never waits for DMA; checking
         * every 30ms preserves the existing absolute media clock. */
        if(sound&&now>=sound_next){
            sound_next=now+30UL;
            if(sound_poll()<0){error="Sound Blaster playback failed or underrun";break;}
        }
#endif
        if(now>=duration){
            /* The wall/audio deadline is unchanged. Reaching it is not a
             * full delivery if the deadline forced video frames to be skipped. */
            overrun=rendered!=frames || last!=frames-1;
            result=0;break;
        }
        target=now*fps/1000UL;if(target>=frames)target=frames-1;
        if(target!=last){if(!draw_frame(target,0))break;}
        else usleep(10000UL);
    }
    elapsed=clock_ms()-start;
    /* A hold is a successful preview-completion marker. An already
     * missed frame must report Overrun without waiting for another key.
     * Keep result clear here so the normal audio drain still runs. */
    if(!result&&hold&&!overrun&&!stop_requested()){
        held=1;write(1,"BUDDY_HOLD\n",11);
        while(!stop_requested()){
#ifdef BUDDY_NANOX
            if(sound && sound_poll()<0){error="Sound Blaster playback failed or underrun";result=1;break;}
#endif
            usleep(10000UL);
        }
    }
done:
    if(owned&&!timing_started)startup_ms=clock_ms()-owned_start;
    const int stopped=stop_requested();
    if(stopped&&!held){reason="Stopped";error="";result=0;}
#ifdef BUDDY_NANOX
    /* Stop DMA before snapshot I/O or the Nano-X close can delay it. */
    if(sound && stopped)sound_finish(1);
#endif
    if(owned&&shot){
        if(!snapshot_ready)
            puts("snapshot=not-written (no complete current frame)");
        else if(!snapshot_destination(shot))result=1;
        else if(!snapshot(shot)){error="snapshot write failed";result=1;}
    }
#ifdef BUDDY_NANOX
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
    else if(overrun){
        /* Only classify after ordinary audio drain and screen/cache cleanup.
         * Never truncate sound or mislabel a deliberate early cancellation. */
        reason="Overrun";error="video frame deadline missed";result=1;
    }
    printf("status=%s error=%s held_after_timing=%d\n",reason,*error?error:"none",held);
    printf("frames=%lu/%lu last=%lu unshown=%lu\n",rendered,frames,last,frames-rendered);
    printf("duration_ms=%lu elapsed_ms=%lu opening_before_clock=1\n",duration,elapsed);
    printf("cached=%d cache_bytes=%lu preload_ms=%lu startup_ms=%lu\n",cached,cache_bytes,preload_ms,startup_ms);
    printf("cache_copy_bytes=%lu active_ms=%lu\n",cache_copy_bytes,startup_ms+elapsed);
    printf("fps=%u video_bytes_read=%lu\n",fps,video_bytes);
#ifdef BUDDY_NANOX
    printf("audio=%s\n",sound?(sound_offset?"embedded":"sidecar"):"off");
#endif
    printf("read_ms=%lu validate_ms=%lu draw_ms=%lu\n",read_ms,check_ms,draw_ms);
    printf("max_read_ms=%lu max_service_gap_ms=%lu\n",max_read,max_poll);
#ifndef BUDDY_NANOX
    printf("mode=%u restored=%u release_error=%d\n",screen_info.old_mode,screen_info.restored_mode,screen_info.release_error);
    printf("installed_mode=%u bios_kb=%u viewport_word=%u\n",screen_info.installed_mode,screen_info.bios_kb,screen_info.viewport_word);
    printf("rows=%u installed=%u restored=%u scanline=%u\n",screen_info.old_rows,screen_info.installed_rows,screen_info.restored_rows,screen_info.installed_scanline);
#endif
    if(file>=0)close(file);
    free(index_spans);free(packet);
    return result||screen_info.release_error;
}
