#!/usr/bin/perl
# SPDX-License-Identifier: GPL-3.0-or-later
# macOS system Perl (if present); core modules only. No daemon installation.
use strict;
use warnings;
use Fcntl qw(O_RDONLY O_NOFOLLOW SEEK_SET);
use IO::Socket::INET;
use IO::Select;
use Time::HiRes qw(time);

sub private_v4 {
    my ($ip) = @_;
    return 0 if !$ip || $ip !~ /\A(?:0|[1-9][0-9]{0,2})(?:\.(?:0|[1-9][0-9]{0,2})){3}\z/;
    my @b = split /\./, $ip;
    return 0 if grep { $_ > 255 } @b;
    return $b[0] == 10 || ($b[0] == 172 && $b[1] >= 16 && $b[1] <= 31)
                       || ($b[0] == 192 && $b[1] == 168);
}

sub write_all {
    my ($peer, $buf) = @_;
    my $off = 0;
    my $wait = IO::Select->new($peer);
    while ($off < length($buf)) {
        return 0 unless $wait->can_write(30);
        my $n = syswrite($peer, $buf, length($buf) - $off, $off);
        return 0 if !defined($n) || !$n;
        $off += $n;
    }
    return 1;
}

sub header {
    my ($peer, $status, $size) = @_;
    return write_all($peer, "HTTP/1.0 $status\r\nContent-Type: application/octet-stream\r\n".
                            "Content-Length: $size\r\nConnection: close\r\n\r\n");
}

sub request {
    my ($peer) = @_;
    my $wait = IO::Select->new($peer);
    my $head = '';
    my $deadline = time + 5;
    while (length($head) < 4096) {
        my $left = $deadline - time;
        return if $left <= 0 || !$wait->can_read($left);
        my $n = sysread($peer, $head, 4096 - length($head), length($head));
        return if !defined($n) || !$n;
        if (index($head, "\r\n\r\n") >= 0) {
            return $head =~ /\A([A-Z]+) ([^\x00-\x20\x7f]+) HTTP\/1\.[01]\r\n/;
        }
    }
    return;
}

my ($movie, $bind, $port, $client) = @ARGV;
if (@ARGV < 2 || @ARGV > 4) {
    die "Usage: $0 MOVIE.R16 PRIVATE_HOST_IPV4 [PORT [PRIVATE_ELKS_IPV4]]\n";
}
$port = 8086 unless defined $port;
die "Use a private dotted IPv4 address for the host and optional ELKS device.\n"
    unless private_v4($bind) && (!defined($client) || private_v4($client));
die "Choose a port from 1024 to 65535.\n"
    unless $port =~ /\A[1-9][0-9]{3,4}\z/ && $port >= 1024 && $port <= 65535;
die "Choose a regular .R16 file, not a directory or link.\n"
    unless $movie =~ /\.r16\z/i && -f $movie && !-l $movie;
sysopen(my $file, $movie, O_RDONLY | O_NOFOLLOW) or die "Open selected movie: $!\n";
die "The selected movie is empty or not a regular file.\n"
    unless -f $file && -s $file;

my $listener = IO::Socket::INET->new(LocalAddr => $bind, LocalPort => $port,
                                      Listen => 4, ReuseAddr => 1, Proto => 'tcp')
    or die "Listen on ${bind}:${port}: $!\n";
local $SIG{PIPE} = 'IGNORE';
$| = 1;
print "Trusted LAN only. Ctrl+C to stop. ELKS command:\n";
print "  urlget http://${bind}:${port}/MOVIE.R16 > MOVIE.R16\n";
while (my $peer = $listener->accept()) {
    $peer->blocking(0);
    my $ip = $peer->peerhost();
    my ($method, $route) = request($peer);
    if (!private_v4($ip) || (defined($client) && $client ne $ip)) {
        header($peer, '403 Forbidden', 0);
    } else {
        if (!defined($method)) {
            header($peer, '400 Bad Request', 0);
        } elsif ($method ne 'GET' && $method ne 'HEAD') {
            header($peer, '405 Method Not Allowed', 0);
        } elsif ($route ne '/MOVIE.R16') {
            header($peer, '404 Not Found', 0);
        } else {
            my $size = -s $file;
            if (!$size || !sysseek($file, 0, SEEK_SET)) {
                header($peer, '500 File Unavailable', 0);
            } elsif (header($peer, '200 OK', $size) && $method eq 'GET') {
                my $left = $size;
                while ($left > 0) {
                    my $n = sysread($file, my $buf, $left < 16384 ? $left : 16384);
                    last if !defined($n) || !$n || !write_all($peer, $buf);
                    $left -= $n;
                }
            }
        }
    }
    close($peer);
}
