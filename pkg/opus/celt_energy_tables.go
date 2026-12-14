package opus

// CELT decoding is based on libopus 1.5.2:
// celt/celt_decoder.c, celt/quant_bands.c, celt/laplace.c, celt/celt.c,
// celt/celt.h, celt/rate.c, celt/rate.h, celt/modes.c, celt/cwrs.c,
// celt/bands.c, celt/vq.c, celt/mathops.h, celt/mdct.c, celt/static_modes_float.h and src/opus_decoder.c.
// Copyright (c) 2007-2008 CSIRO
// Copyright (c) 2007-2010 Xiph.Org Foundation
// Copyright (c) 2008-2009 Gregory Maxwell
// Copyright (c) 2007-2009 Timothy B. Terriberry
// Copyright (c) 2010 Xiph.Org Foundation, Skype Limited
// Written by Jean-Marc Valin, Gregory Maxwell, Timothy B. Terriberry and Koen Vos
//
// Redistribution and use in source and binary forms, with or without
// modification, are permitted provided that the following conditions are met:
//
// - Redistributions of source code must retain the above copyright notice,
//   this list of conditions and the following disclaimer.
// - Redistributions in binary form must reproduce the above copyright notice,
//   this list of conditions and the following disclaimer in the documentation
//   and/or other materials provided with the distribution.
//
// THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
// ``AS IS'' AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED
// TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR
// PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT OWNER OR CONTRIBUTORS
// BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR
// CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF
// SUBSTITUTE GOODS OR SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS
// INTERRUPTION) HOWEVER CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN
// CONTRACT, STRICT LIABILITY, OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE)
// ARISING IN ANY WAY OUT OF THE USE OF THIS SOFTWARE, EVEN IF ADVISED OF THE
// POSSIBILITY OF SUCH DAMAGE.

// Indexed by LM, intra flag and band. Each pair is the probability of zero
// and the decay parameter, both in Q8.
var celtEnergyModel = [4][2][celtBandCount][2]uint8{
	{
		{{72, 127}, {65, 129}, {66, 128}, {65, 128}, {64, 128}, {62, 128}, {64, 128}, {64, 128}, {92, 78}, {92, 79}, {92, 78}, {90, 79}, {116, 41}, {115, 40}, {114, 40}, {132, 26}, {132, 26}, {145, 17}, {161, 12}, {176, 10}, {177, 11}},
		{{24, 179}, {48, 138}, {54, 135}, {54, 132}, {53, 134}, {56, 133}, {55, 132}, {55, 132}, {61, 114}, {70, 96}, {74, 88}, {75, 88}, {87, 74}, {89, 66}, {91, 67}, {100, 59}, {108, 50}, {120, 40}, {122, 37}, {97, 43}, {78, 50}},
	},
	{
		{{83, 78}, {84, 81}, {88, 75}, {86, 74}, {87, 71}, {90, 73}, {93, 74}, {93, 74}, {109, 40}, {114, 36}, {117, 34}, {117, 34}, {143, 17}, {145, 18}, {146, 19}, {162, 12}, {165, 10}, {178, 7}, {189, 6}, {190, 8}, {177, 9}},
		{{23, 178}, {54, 115}, {63, 102}, {66, 98}, {69, 99}, {74, 89}, {71, 91}, {73, 91}, {78, 89}, {86, 80}, {92, 66}, {93, 64}, {102, 59}, {103, 60}, {104, 60}, {117, 52}, {123, 44}, {138, 35}, {133, 31}, {97, 38}, {77, 45}},
	},
	{
		{{61, 90}, {93, 60}, {105, 42}, {107, 41}, {110, 45}, {116, 38}, {113, 38}, {112, 38}, {124, 26}, {132, 27}, {136, 19}, {140, 20}, {155, 14}, {159, 16}, {158, 18}, {170, 13}, {177, 10}, {187, 8}, {192, 6}, {175, 9}, {159, 10}},
		{{21, 178}, {59, 110}, {71, 86}, {75, 85}, {84, 83}, {91, 66}, {88, 73}, {87, 72}, {92, 75}, {98, 72}, {105, 58}, {107, 54}, {115, 52}, {114, 55}, {112, 56}, {129, 51}, {132, 40}, {150, 33}, {140, 29}, {98, 35}, {77, 42}},
	},
	{
		{{42, 121}, {96, 66}, {108, 43}, {111, 40}, {117, 44}, {123, 32}, {120, 36}, {119, 33}, {127, 33}, {134, 34}, {139, 21}, {147, 23}, {152, 20}, {158, 25}, {154, 26}, {166, 21}, {173, 16}, {184, 13}, {184, 10}, {150, 13}, {139, 15}},
		{{22, 178}, {63, 114}, {74, 82}, {84, 83}, {92, 82}, {103, 62}, {96, 72}, {96, 67}, {101, 73}, {107, 72}, {113, 55}, {118, 52}, {125, 52}, {118, 52}, {117, 55}, {135, 49}, {137, 39}, {157, 32}, {145, 29}, {97, 33}, {77, 40}},
	},
}
