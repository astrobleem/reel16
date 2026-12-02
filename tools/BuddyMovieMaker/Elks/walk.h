/* Display-independent WZR1 playback for the VGA and window backends.
 * Only accepts a packet already checked by validate_packet in runs.S.
 * Each cell packs the left pixel in the high nibble and right in the low.
 * Splits long runs so both backends service input after at most 512 cells. */
static int walk_packet(const unsigned char *commands)
{
    unsigned cmd,count,cell=0,n,budget=512;unsigned char value;
    while(cell<8000){
        cmd=commands[0]|((unsigned)commands[1]<<8);commands+=2;
        count=cmd&0x7fff;value=0;if(cmd&0x8000)value=*commands++;
        while(count){
            n=count;if(n>budget)n=budget;
            write_cells(cell,n,value,(cmd&0x8000)?0:commands);
            if(!(cmd&0x8000))commands+=n;
            cell+=n;count-=n;budget-=n;
            if(!budget){if(!frame_pump())return 0;budget=512;}
        }
    }
    return 1;
}
