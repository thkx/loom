package memoryeval

import (
 "bytes"
 "encoding/json"
 "fmt"
 "io"
 "strings"
)

// AnnotationQualityReport contains aggregate-only worksheet diagnostics.
type AnnotationQualityReport struct {
 Version int \`json:"version"\`
 Queries int \`json:"queries"\`
 Candidates int \`json:"candidates"\`
 QueriesBySplit map[string]int \`json:"queries_by_split"\`
 QueriesByCategory map[string]int \`json:"queries_by_category"\`
 CandidatesBySplit map[string]int \`json:"candidates_by_split"\`
 CandidatesByKind map[string]int \`json:"candidates_by_kind"\`
 Labels map[string]int \`json:"labels"\`
 EvidenceAliasesReused int \`json:"evidence_aliases_reused"\`
 RepeatedEvidenceReferences int \`json:"repeated_evidence_references"\`
 CrossSplitFamilyLeaks int \`json:"cross_split_family_leaks"\`
 SplitIsolation string \`json:"split_isolation"\`
}

// AnalyzeWorksheet validates the canonical converter contract before reporting
// aggregate counts. It never emits query text, excerpts, or source identities.
func AnalyzeWorksheet(worksheetReader, manifestReader io.Reader) (AnnotationQualityReport, error) {
 var report AnnotationQualityReport
 if worksheetReader == nil || manifestReader == nil { return report, fmt.Errorf("worksheet and manifest are required") }
 wb, err := io.ReadAll(io.LimitReader(worksheetReader, maxWorksheetBytes+1)); if err != nil { return report, err }
 mb, err := io.ReadAll(io.LimitReader(manifestReader, maxWorksheetBytes+1)); if err != nil { return report, err }
 if len(wb)>maxWorksheetBytes || len(mb)>maxWorksheetBytes { return report, fmt.Errorf("worksheet or manifest exceeds %d bytes", maxWorksheetBytes) }
 var validated bytes.Buffer
 if err := ConvertWorksheet(bytes.NewReader(wb), bytes.NewReader(mb), &validated); err != nil { return report, fmt.Errorf("validate annotation worksheet: %w", err) }
 var worksheet annotationWorksheet
 if err := decodeBoundedStrict(bytes.NewReader(wb), &worksheet); err != nil { return report, err }
 var manifest corpusManifest
 if err := decodeBoundedStrict(bytes.NewReader(mb), &manifest); err != nil { return report, err }
 report = AnnotationQualityReport{Version:1, QueriesBySplit:map[string]int{}, QueriesByCategory:map[string]int{}, CandidatesBySplit:map[string]int{}, CandidatesByKind:map[string]int{}, Labels:map[string]int{"relevant":0,"partially_relevant":0,"hard_negative":0,"ignore":0,"unlabelled":0}, SplitIsolation:"pass"}
 kinds := make(map[string]string,len(manifest.EvidenceSources))
 for _, src := range manifest.EvidenceSources { kinds[src.EvidenceAlias]=src.Kind }
 uses := map[string]int{}
 for _, q := range worksheet.Queries {
  split:=strings.TrimSpace(q.Split); if split=="" { split="(unspecified)" }
  category:=strings.TrimSpace(q.Category); if category=="" { category="(unspecified)" }
  report.Queries++; report.QueriesBySplit[split]++; report.QueriesByCategory[category]++
  for _, c := range q.Candidates {
   report.Candidates++; report.CandidatesBySplit[split]++
   kind:=strings.TrimSpace(c.Kind); if kind=="" { kind=kinds[c.EvidenceAlias] }; report.CandidatesByKind[kind]++
   label:=strings.TrimSpace(c.Label); if label=="" { label="unlabelled" }; report.Labels[label]++
   uses[c.EvidenceAlias]++
  }
 }
 for _, count := range uses { if count>1 { report.EvidenceAliasesReused++; report.RepeatedEvidenceReferences+=count-1 } }
 return report,nil
}

// EncodeAnnotationQualityReport writes deterministic indented JSON.
func EncodeAnnotationQualityReport(report AnnotationQualityReport, output io.Writer) error {
 if output==nil { return fmt.Errorf("output is required") }
 var b bytes.Buffer
 enc:=json.NewEncoder(&b); enc.SetIndent("","  ")
 if err:=enc.Encode(report); err!=nil { return err }
 n,err:=output.Write(b.Bytes()); if err!=nil{return err}; if n!=b.Len(){return io.ErrShortWrite}; return nil
}
