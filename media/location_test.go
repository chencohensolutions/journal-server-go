package media

import "testing"

func TestLocationFromEXIF(t *testing.T) {
	fields := map[string]string{
		"exif-ifd3-GPSLatitude": "32/1 50/1 49947000/1000000", "exif-ifd3-GPSLatitudeRef": "N",
		"exif-ifd3-GPSLongitude": "73/1 59/1 0/1", "exif-ifd3-GPSLongitudeRef": "W",
	}
	p := LocationFromEXIF(fields)
	if p == nil || p.Lat < 32.8472 || p.Lat > 32.8473 || p.Lon > -73.98 || p.Lon < -73.99 {
		t.Errorf("got %+v", p)
	}
	if p := LocationFromEXIF(nil); p != nil {
		t.Errorf("nothing parsed as %+v", p)
	}
	fields["exif-ifd3-GPSLatitude"], fields["exif-ifd3-GPSLongitude"] = "0/1 0/1 0/1", "0/1 0/1 0/1"
	if p := LocationFromEXIF(fields); p != nil {
		t.Errorf("0,0 is no place: %+v", p)
	}
}

func TestLocationFromTags(t *testing.T) {
	if p := LocationFromTags(map[string]string{"location": "+32.0853+034.7818/"}); p == nil || p.Lat != 32.0853 || p.Lon != 34.7818 {
		t.Errorf("ISO 6709: %+v", p)
	}
	for _, none := range []string{"", "here", "+00.0000+000.0000/", "+92.0000+034.7818/"} {
		if p := LocationFromTags(map[string]string{"location": none}); p != nil {
			t.Errorf("%q: %+v", none, p)
		}
	}
}
