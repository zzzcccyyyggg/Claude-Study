package vmagent

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
	"wscompute/station"
)

const (
	pdfFileLimit    = 256 << 20
	pdfBatchLimit   = 512 << 20
	pdfPictureLimit = 16 << 20
	pdfMaxSide      = 2048
)

var (
	errPDFFile      = fileFailure("badpdf", "PDF 文件无效或需要密码")
	errPDFPage      = fileFailure("badpages", "PDF 页码超出范围")
	errPDFPageLimit = fileFailure("badpages", "PDF 转图片最多选择 20 页")
)

// This is a fixed program. Its only inputs are a validated page specification
// and the count of numbered snapshots. No filenames or program text come
// from the client. Only the PDF page tree is used, never document actions.
const pdfAssembleProgram = `
function reject(marker) {
    print(marker);
    throw new Error("invalid document");
}
function main() {
    var count=Number(scriptArgs[0]);
    var selection=scriptArgs[1];
    var result=new PDFDocument();
    for (var file=1;file<=count;file++) {
        var input=new PDFDocument("input"+file+".pdf");
        var size=input.countPages();
        if (input.needsPassword() || size<1) reject("DENY_FILE");
        if (selection==="all") {
            for(var i=0;i<size;i++) result.graftPage(-1,input,i);
        } else {
            var chunks=selection.split(",");
            for(var k=0;k<chunks.length;k++){
                var range=chunks[k].split("-");
                var first=Number(range[0]);
                var last=Number(range[range.length-1]);
                if(first<1||last<1||first>size||last>size) reject("DENY_PAGE");
                var step=first<=last?1:-1;
                for(var p=first;p!==last+step;p+=step) result.graftPage(-1,input,p-1);
            }
        }
    }
    result.save("output.pdf","garbage");
    print(result.countPages());
}
main();
`

// Page numbers are expanded by station.PDFImagePages and serialized back to
// decimal. The output index, not the source page, determines the ZIP entry.
const pdfPicturesProgram = `
function reject(marker) {
    print(marker);
    throw new Error("invalid document");
}
function paint(pdf,index,pageNumber){
    var page=pdf.loadPage(pageNumber-1);
    var bounds=page.getBounds();
    var side=Math.max(bounds[2]-bounds[0],bounds[3]-bounds[1]);
    if (!isFinite(side)||bounds[2]<=bounds[0]||bounds[3]<=bounds[1]) reject("DENY_FILE");
    var factor=Math.min(2048/side,2);
    var transform=[factor,0,0,factor,-factor*bounds[0],-factor*bounds[1]];
    var pixels=page.toPixmap(transform,ColorSpace.DeviceRGB,false);
    if (Math.max(pixels.getWidth(),pixels.getHeight())>2048) reject("DENY_FILE");
    pixels.saveAsPNG(("0"+index).slice(-2)+".png");
}
function main(){
    var input=new PDFDocument("input.pdf");
    var size=input.countPages();
    if (size<=0||input.needsPassword()) reject("DENY_FILE");
    var count=scriptArgs.length||size;
    if (count>20) reject("DENY_COUNT");
    var order=[];
    for (var i=0;i<count;i++){
        var page=scriptArgs.length?Number(scriptArgs[i]):i+1;
        if (page>size||page<1) reject("DENY_PAGE");
        order.push(page);
    }
    for (var k=0;k<count;k++){
        paint(input,k+1,order[k]);
        gc();
    }
    print(count);
}
main();
`

func (w *taskDir) checkPDF(name string) error {
	file, _, e := openCopySource(w.root, name)
	if e != nil {
		return e
	}
	defer file.Close()
	var header [5]byte
	if _, e = io.ReadFull(file, header[:]); e != nil || string(header[:]) != "%PDF-" {
		return errPDFFile
	}
	return nil
}

func (w *taskDir) pdfTask(ctx context.Context, id string, q station.TaskRequest) (out station.TaskResult, err error) {
	files, e, known := q.ExternalArguments()
	if !known || e != nil {
		return out, errFolderRequest
	}
	script, source := "merge.js", pdfAssembleProgram
	prefix := "merged-"
	args := []string{strconv.Itoa(len(files)), "all"}
	pictures := q.Task == "PDF转图片"
	switch q.Task {
	case "PDF合并":
	case "PDF拆分":
		prefix = "pages-"
		args[1] = q.Args[1]
	case "PDF转图片":
		script, source = "pages.js", pdfPicturesProgram
		args = nil
		if len(q.Args) == 2 {
			pages, e := station.PDFImagePages(q.Args[1])
			if e != nil {
				return out, errFolderRequest
			}
			for _, p := range pages {
				args = append(args, strconv.Itoa(p))
			}
		}
	default:
		return out, errFolderRequest
	}
	var total int64
	for idx, logical := range files {
		name := fmt.Sprintf("input%d.pdf", idx+1)
		if pictures {
			name = "input.pdf"
		}
		n, e := w.copyIn(ctx, logical, name, min(pdfFileLimit, pdfBatchLimit-total))
		if e != nil {
			return out, e
		}
		total += n
		if e = w.checkPDF(name); e != nil {
			return out, e
		}
	}
	f, e := w.root.OpenFile(script, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return out, e
	}
	_, e = f.WriteString(source)
	if e = errors.Join(e, f.Close()); e != nil {
		return out, e
	}
	raw, _, e := w.execute(ctx, "mutool.exe", append([]string{"run", script}, args...), nil, 10*time.Minute)
	s := strings.TrimSpace(string(raw))
	if e != nil {
		if !errors.Is(e, errToolRun) {
			return out, e
		}
		switch s {
		case "DENY_COUNT":
			return out, errPDFPageLimit
		case "DENY_PAGE":
			return out, errPDFPage
		default:
			return out, errPDFFile
		}
	}
	count, e := strconv.Atoi(s)
	if e != nil || count < 1 {
		return out, errPDFFile
	}
	if pictures {
		if count > 20 || len(args) != 0 && count != len(args) {
			return out, errPDFPageLimit
		}
		return w.packagePDFImages(ctx, id, count)
	}
	if e = w.checkPDF("output.pdf"); e != nil {
		return out, e
	}
	return w.publish(ctx, "output.pdf", "成果/"+prefix+id+".pdf", (4<<30)-1)
}

// Decode and re-encode one page at a time. This validates the PNG stream
// and strips auxiliary metadata before publishing the image.
func (w *taskDir) pdfPagePNG(name string) ([]byte, error) {
	f, st, e := openCopySource(w.root, name)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	if st.Size() < 1 || st.Size() > pdfPictureLimit {
		return nil, errTooLarge
	}
	raw, e := io.ReadAll(io.LimitReader(f, st.Size()))
	if e != nil {
		return nil, e
	}
	cfg, e := png.DecodeConfig(bytes.NewReader(raw))
	if e != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > pdfMaxSide || cfg.Height > pdfMaxSide {
		return nil, errPDFFile
	}
	frame, e := png.Decode(bytes.NewReader(raw))
	if e != nil {
		return nil, errPDFFile
	}
	var stripped bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	if e = encoder.Encode(&stripped, frame); e != nil {
		return nil, e
	}
	if stripped.Len() > pdfPictureLimit {
		return nil, errTooLarge
	}
	return stripped.Bytes(), nil
}

func (w *taskDir) packagePDFImages(ctx context.Context, id string, count int) (station.TaskResult, error) {
	if count < 1 || count > 20 {
		return station.TaskResult{}, errPDFPageLimit
	}
	return w.files.stageResult(ctx, "成果/pdf-images-"+id+".zip", pdfFileLimit, func(dst io.Writer) error {
		z := zip.NewWriter(dst)
		total := 0
		for i := 1; i <= count; i++ {
			if e := ctx.Err(); e != nil {
				return e
			}
			name := fmt.Sprintf("%02d.png", i)
			data, e := w.pdfPagePNG(name)
			if e != nil {
				return e
			}
			total += len(data) + 128
			if total > pdfFileLimit {
				return errTooLarge
			}
			entry, e := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
			if e != nil {
				return e
			}
			if _, e = entry.Write(data); e != nil {
				return e
			}
		}
		return z.Close()
	})
}
