package media

import (
	"context"
	"regexp"
	"strconv"
	"strings"
)

// ReadLocation reads where the photo or video at path was taken, from its own tags; nil when it has none, or they
// can't be read. For files that come without a phone saying where: Talk's (finishTalk), whose previews carry the
// original's EXIF. As ReadCamera, it runs before a turn.
func ReadLocation(ctx context.Context, tools CameraTools, path string, kind Kind) *GeoPoint {
	switch kind {
	case KindAudio:
		return nil
	case KindVideo:
		return LocationFromTags(videoTags(ctx, tools.ffprobe, path))
	}
	return LocationFromEXIF(photoFields(ctx, tools, path,
		"exif-ifd3-GPSLatitude", "exif-ifd3-GPSLatitudeRef", "exif-ifd3-GPSLongitude", "exif-ifd3-GPSLongitudeRef"))
}

// LocationFromEXIF is a photo's place from its EXIF fields as vipsheader names them (their descriptions cut off); nil
// without one.
func LocationFromEXIF(fields map[string]string) *GeoPoint {
	lat, okLat := gpsDegrees(fields["exif-ifd3-GPSLatitude"], fields["exif-ifd3-GPSLatitudeRef"], "S")
	lon, okLon := gpsDegrees(fields["exif-ifd3-GPSLongitude"], fields["exif-ifd3-GPSLongitudeRef"], "W")
	if !okLat || !okLon {
		return nil
	}
	return onEarth(lat, lon)
}

// LocationFromTags is a video's place from its container's tags as ffprobe shows them; nil without one.
func LocationFromTags(tags map[string]string) *GeoPoint {
	m := iso6709Point.FindStringSubmatch(tags["location"])
	if m == nil {
		return nil
	}
	lat, errLat := strconv.ParseFloat(m[1], 64)
	lon, errLon := strconv.ParseFloat(m[2], 64)
	if errLat != nil || errLon != nil {
		return nil
	}
	return onEarth(lat, lon)
}

// onEarth is the point, or nil for one that can't be: out of range, or 0,0, which cameras write for "not known".
func onEarth(lat, lon float64) *GeoPoint {
	if lat == 0 && lon == 0 || !(lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180) {
		return nil
	}
	return &GeoPoint{Lat: lat, Lon: lon}
}

// iso6709Point matches a video's location tag, "+32.0853+034.7818/" or "+32.0853+034.7818+012.000/".
var iso6709Point = regexp.MustCompile(`^([+-]\d+(?:\.\d+)?)([+-]\d+(?:\.\d+)?)`)

// gpsDegrees parses EXIF's degrees, minutes and seconds ("32/1 50/1 49947000/1000000"), negative when
// ref is negativeRef.
func gpsDegrees(value, ref, negativeRef string) (float64, bool) {
	parts := strings.Fields(value)
	if len(parts) != 3 {
		return 0, false
	}
	var degrees float64
	for i, part := range parts {
		num, den, ok := strings.Cut(part, "/")
		n, errN := strconv.ParseFloat(num, 64)
		d, errD := strconv.ParseFloat(den, 64)
		if !ok || errN != nil || errD != nil || d == 0 {
			return 0, false
		}
		degrees += n / d / []float64{1, 60, 3600}[i]
	}
	if strings.EqualFold(ref, negativeRef) {
		degrees = -degrees
	}
	return degrees, true
}
