'use strict';

const outputLayoutNames = {
  full:'Vollbild', columns:'Nebeneinander', rows:'Übereinander', 'left-two':'Groß links, zwei rechts',
  'top-two':'Groß oben, zwei unten', 'three-wide':'Drei nebeneinander', grid:'2 × 2',
  'left-three':'Groß links, drei rechts'
};
const outputOperations = new Set();

function outputRow(output) {
  const id = esc(output.id);
  const status = model.health?.get(output.id);
  const names = output.viewIds.map(id => views().find(view => view.id === id)?.name || 'Ansicht fehlt');
  return `<div class="item stream-row" data-stream-status="${id}">
    <div class="avatar">${icon('streams')}</div><div class="iteminfo">
      <strong>${esc(output.name)}</strong>
      <small>${esc(outputLayoutNames[output.layout])} · ${output.width} × ${output.height} · ${output.fps} FPS</small>
      <small>${esc(names.join(' · '))}</small><div class="mono stream-address">${esc(streamAddress(output.id))}</div>
      <small data-stream-detail>RTSP-Status wird geprüft …</small>
      ${model.state.outputRestartPending?.[output.id]?'<div class="pending-change">Neustart ausstehend</div>':''}
    </div>
    <div class="stream-row-actions">
      <span class="stream-badge ${esc(status?.state||'')}" data-stream-badge>${streamStateLabels[status?.state]||'Wird geprüft'}</span>
      <label class="stream-switch"><input type="checkbox" data-output-toggle="${id}" ${output.enabled?'checked':''}>Aktiv</label>
      <div class="stream-controls">
        <button class="btn sm" data-output-action="start" data-output-id="${id}" ${output.enabled?'':'disabled'}>Starten</button>
        <button class="btn sm" data-output-action="stop" data-output-id="${id}">Stoppen</button>
        <button class="btn sm" data-output-action="restart" data-output-id="${id}" ${output.enabled?'':'disabled'}>Neu starten</button>
        <button class="btn sm" data-operations="stream-diagnostics" data-view="${id}" ${status?.state==='unhealthy'?'':'hidden'} data-stream-diagnostic>Diagnose</button>
      </div>
      <button class="btn sm" data-action="copy-url" data-value="${id}">Kopieren</button>
      <button class="btn sm" data-output-action="rename" data-output-id="${id}">Umbenennen</button>
      <button class="btn sm" data-output-action="edit" data-output-id="${id}">Bearbeiten</button>
      ${trashButton('delete-output',output.id,'Ausgabestream löschen')}
    </div></div>`;
}

function outputGrid(tiles, content, aspect='16 / 9') {
  return `<div class="output-grid" data-aspect="${aspect}">${tiles.map((tile, i) =>
    `<div class="output-tile" data-column="${tile.x+1} / span ${tile.w}" data-row="${tile.y+1} / span ${tile.h}">${content(i)}</div>`
  ).join('')}</div>`;
}

function openOutputWizard(existing) {
  if (!views().length) {
    showDialog('Ansicht erforderlich','<p>Lege im Ansichten-Editor mindestens eine Ansicht an.</p>','Zum Editor',async()=>{await navigate('editor')});
    return;
  }
  const layouts = model.state.outputLayouts;
  const draft = existing ? {...existing,viewIds:[...existing.viewIds]} : {
    name:'', layout:'full', viewIds:[''], width:1920, height:1080, fps:15, go1984Compatibility:false
  };
  let step = 0;
  let preview = null;
  let renderer = null;
  let dragged = -1;
  const dialog = document.createElement('dialog');
  dialog.className = 'output-wizard';
  dialog.setAttribute('aria-labelledby','outputWizardTitle');
  document.body.append(dialog);
  dialog.addEventListener('close',()=>{
    preview?.abort();
    renderer?.gl.getExtension('WEBGL_lose_context')?.loseContext();
    dialog.remove();
  });
  dialog.addEventListener('cancel',event=>{if(dialog.dataset.saving)event.preventDefault()});
  const headings = ['Anzahl der Ansichten','Anordnung','Ansichten zuordnen','Ausgabe konfigurieren'];
  const viewOptions = id => '<option value="">Ansicht auswählen</option>'+camList().map(camera=>{
    const options = views().filter(view=>view.cameraId===camera.id);
    return options.length ? `<optgroup label="${esc(camera.name)}">${options.map(view=>
      `<option value="${esc(view.id)}" ${view.id===id?'selected':''}>${esc(view.name)}</option>`
    ).join('')}</optgroup>` : '';
  }).join('');

  function syncAssignment() {
    draft.viewIds.forEach((id,index)=>{
      const tile = dialog.querySelector(`[data-assignment="${index}"]`);
      const view = views().find(v=>v.id===id);
      const camera = camList().find(c=>c.id===view?.cameraId);
      if (!tile) return;
      tile.querySelector('span').textContent = view ? camera.name+' · '+view.name : 'Ansicht auswählen';
      const canvas = tile.querySelector('canvas');
      canvas.hidden = true;
      tile.draggable = Boolean(view);
    });
    startPreview();
  }

  function startPreview() {
    preview?.abort();
    const active = new AbortController();
    preview = active;
    const selected = draft.viewIds.map(id=>views().find(view=>view.id===id));
    for (const cameraId of new Set(selected.filter(Boolean).map(view=>view.cameraId))) {
      drawCamera(cameraId,selected,active.signal);
    }
  }

  async function drawCamera(cameraId, selected, signal) {
    const camera = camList().find(item=>item.id===cameraId);
    let after = '0';
    while (!signal.aborted) {
      try {
        const url = '/api/preview/frame?'+new URLSearchParams({camera:cameraId,after});
        const response = await fetch(url,{signal,cache:'no-store'});
        if (!response.ok) throw Error('Vorschau nicht verfügbar');
        after = response.headers.get('X-Spherelay-Frame') || '0';
        const bitmap = await createImageBitmap(await response.blob());
        try {
          if (signal.aborted) return;
          renderer ??= makePreviewRenderer();
          const {gl,panoramic,circle} = renderer;
          gl.texImage2D(gl.TEXTURE_2D,0,gl.RGBA,gl.RGBA,gl.UNSIGNED_BYTE,bitmap);
          gl.uniform1f(panoramic,camera.projection==='equirect'?1:0);
          gl.uniform3fv(circle,(response.headers.get('X-Spherelay-Circle')||'.5,.5,1').split(',').slice(0,3).map(Number));
          selected.forEach((view,index)=>{
            if (view?.cameraId!==cameraId) return;
            const canvas = dialog.querySelector(`[data-assignment="${index}"] canvas`);
            if (!canvas) return;
            renderProjectedView(view,canvas,480,300,renderer);
            canvas.hidden = false;
          });
        } finally {
          bitmap.close();
        }
      } catch (_) {
        if (signal.aborted) return;
        selected.forEach((view,index)=>{
          if (view?.cameraId!==cameraId) return;
          const tile = dialog.querySelector(`[data-assignment="${index}"]`);
          tile.querySelector('canvas').style.removeProperty('display');
          tile.querySelector('canvas').hidden = true;
        });
        await new Promise(resolve=>setTimeout(resolve,2000));
      }
    }
  }

  function renderStep() {
    preview?.abort();
    const tiles = layouts[draft.layout];
    const count = draft.viewIds.length;
    const previewGrid = interactive => outputGrid(tiles,i=>interactive?
      `<button type="button" class="output-assignment" data-assignment="${i}" aria-label="Feld ${i+1} zuordnen"><canvas hidden></canvas><b>${i+1}</b><span></span></button>`:
      `<div class="output-assignment" data-assignment="${i}"><canvas hidden></canvas><b>${i+1}</b><span></span></div>`,`${draft.width} / ${draft.height}`);
    let body;
    if (step===0) {
      body = `<div class="output-options">${[1,2,3,4].map(n=>
        `<button type="button" class="btn" data-count="${n}" aria-pressed="${n===count}">${n} ${n===1?'Ansicht':'Ansichten'}</button>`
      ).join('')}</div>`;
    } else if (step===1) {
      body = `<div class="output-options layouts">${Object.entries(layouts).filter(([,tiles])=>tiles.length===count).map(([id,tiles])=>
        `<button type="button" class="btn" data-layout="${id}" aria-pressed="${id===draft.layout}">
          ${outputGrid(tiles,i=>String(i+1))}<span>${outputLayoutNames[id]}</span></button>`
      ).join('')}</div>`;
    } else if (step===2) {
      body = `<div class="output-assignment-step">${previewGrid(true)}<div class="output-selects">${draft.viewIds.map((id,i)=>
        `<label class="field">Feld ${i+1}<select required data-slot="${i}">${viewOptions(id)}</select></label>`
      ).join('')}</div></div><p class="help">Klicke ein Feld an, um eine Ansicht zu wählen. Ziehe belegte Felder aufeinander, um sie zu tauschen.</p>`;
    } else {
      body = `<div class="output-assignment-step"><div class="output-final-preview">${previewGrid(false)}</div><div><div class="formgrid">
        <label class="field full">Streamname<input id="outputName" name="name" required maxlength="80" value="${esc(draft.name)}"></label>
        <label class="field">Breite<input name="width" type="number" required min="320" max="3840" step="2" value="${draft.width}"></label>
        <label class="field">Höhe<input name="height" type="number" required min="240" max="2160" step="2" value="${draft.height}"></label>
        <label class="field">Bildrate (FPS)<input name="fps" type="number" required min="1" max="30" value="${draft.fps}"></label>
      </div><label class="switch sectiongap"><input name="go1984" type="checkbox" ${draft.go1984Compatibility?'checked':''}>go1984-Kompatibilität</label>
      <details class="sectiongap"><summary>Wann ist diese Option sinnvoll?</summary><p>Bei Bildfehlern in go1984 codiert Spherelay jedes H.264-Bild als einen Slice. Der Encoder verwendet dafür einen Thread.</p></details></div></div>`;
    }
    dialog.innerHTML = `<form><header><div class="eyebrow">Schritt ${step+1} von 4</div><h2 id="outputWizardTitle">${existing?'Stream bearbeiten':'Stream erstellen'}</h2></header>
      <section><h3>${headings[step]}</h3>${body}</section>
      <p class="help output-error" role="alert"></p>
      <footer class="toolbar"><button type="button" class="btn" data-wizard="cancel">Abbrechen</button>
      ${step>0?'<button type="button" class="btn" data-wizard="back">Zurück</button>':''}
      <div class="output-next">
      ${step<3?'<button type="submit" class="btn primary">Weiter</button>':existing?
        '<button type="submit" class="btn primary">Speichern</button>':
        '<button type="submit" class="btn" value="save">Stream erstellen</button><button type="submit" class="btn primary" value="start">Erstellen und starten</button>'}
      </div></footer></form>`;
    for (const grid of dialog.querySelectorAll('.output-grid')) {
      grid.style.aspectRatio = grid.dataset.aspect;
      for (const tile of grid.children) {
        tile.style.gridColumn = tile.dataset.column;
        tile.style.gridRow = tile.dataset.row;
      }
    }
    if (step>=2) syncAssignment();
    dialog.querySelector('form').onsubmit = submitStep;
  }

  function saveDraftFields() {
    if (step!==3) return;
    const fields = dialog.querySelector('form').elements;
    draft.name = fields.name.value.trim();
    draft.go1984Compatibility = fields.go1984.checked;
    for (const key of ['width','height','fps']) {
      if (fields[key].validity.valid) draft[key] = fields[key].valueAsNumber;
    }
  }

  async function submitStep(event) {
    event.preventDefault();
    if (step<3) {
      step++;
      renderStep();
      dialog.querySelector('section button, section select, #outputName')?.focus();
      return;
    }
    saveDraftFields();
    const feedback = dialog.querySelector('.output-error');
    if (!draft.name) {
      feedback.textContent = 'Bitte einen Streamnamen eingeben.';
      return;
    }
    dialog.dataset.saving = 'true';
    dialog.querySelectorAll('button').forEach(button=>button.disabled=true);
    try {
      const paused = existing ? existing.paused : event.submitter?.value!=='start';
      const result = await api('outputs','POST',{...draft,paused});
      dialog.close();
      await loadState();
      notify(result.startError ? 'Stream gespeichert. '+result.startError : 'Stream gespeichert.',Boolean(result.startError));
      if (result.restartRequired) promptOutputRestart(result.id);
    } catch (error) {
      feedback.textContent = error.message;
    } finally {
      delete dialog.dataset.saving;
      dialog.querySelectorAll('button').forEach(button=>button.disabled=false);
    }
  }

  dialog.addEventListener('click',event=>{
    const button = event.target.closest('button');
    if (!button) return;
    if (button.dataset.wizard==='cancel') dialog.close();
    if (button.dataset.wizard==='back') {
      saveDraftFields();
      step--;
      renderStep();
    }
    if (button.dataset.count) {
      const count = Number(button.dataset.count);
      if (draft.viewIds.length!==count) {
        draft.viewIds = Array.from({length:count},(_,i)=>draft.viewIds[i]||'');
        draft.layout = Object.keys(layouts).find(id=>layouts[id].length===count);
      }
      renderStep();
      dialog.querySelector(`[data-count="${count}"]`).focus();
    }
    if (button.dataset.layout) {
      draft.layout = button.dataset.layout;
      renderStep();
      dialog.querySelector(`[data-layout="${draft.layout}"]`).focus();
    }
    if (button.dataset.assignment!==undefined) {
      const select = dialog.querySelector(`[data-slot="${button.dataset.assignment}"]`);
      select.focus();
      try { select.showPicker?.(); } catch (_) {}
    }
  });
  dialog.addEventListener('input',event=>{
    if (step!==3 || !['width','height'].includes(event.target.name)) return;
    const fields = dialog.querySelector('form').elements;
    if (fields.width.validity.valid && fields.height.validity.valid) {
      dialog.querySelector('.output-final-preview .output-grid').style.aspectRatio = `${fields.width.valueAsNumber} / ${fields.height.valueAsNumber}`;
    }
  });
  dialog.addEventListener('change',event=>{
    if (event.target.dataset.slot===undefined) return;
    draft.viewIds[Number(event.target.dataset.slot)] = event.target.value;
    syncAssignment();
  });
  dialog.addEventListener('dragstart',event=>{
    const tile = event.target.closest('[data-assignment]');
    if (step!==2 || !tile?.draggable) return;
    dragged = Number(tile.dataset.assignment);
    event.dataTransfer.effectAllowed = 'move';
    event.dataTransfer.setData('text/plain',String(dragged));
  });
  dialog.addEventListener('dragend',()=>{dragged=-1});
  dialog.addEventListener('dragover',event=>{
    if (dragged>=0 && event.target.closest('[data-assignment]')) event.preventDefault();
  });
  dialog.addEventListener('drop',event=>{
    const tile = event.target.closest('[data-assignment]');
    if (!tile || dragged<0) return;
    event.preventDefault();
    const target = Number(tile.dataset.assignment);
    [draft.viewIds[dragged],draft.viewIds[target]] = [draft.viewIds[target],draft.viewIds[dragged]];
    draft.viewIds.forEach((id,index)=>{dialog.querySelector(`[data-slot="${index}"]`).value=id});
    dragged = -1;
    syncAssignment();
  });
  renderStep();
  dialog.showModal();
}

function promptOutputRestart(id) {
  const dialog = showDialog('Ausgabestream neu starten?', '<p>Das neue Layout wird beim Neustart übernommen. Der Stream ist kurz unterbrochen.</p>',
    'Jetzt neu starten',async()=>{await api('outputs/control','POST',{id,action:'restart'})});
  dialog.querySelector('#dialogCancel').textContent = 'Später';
}

async function changeOutput(id,action,enabled) {
  if (outputOperations.has(id)) return;
  outputOperations.add(id);
  const row = [...document.querySelectorAll('[data-stream-status]')].find(row=>row.dataset.streamStatus===id);
  row?.querySelectorAll('button,input').forEach(control=>control.disabled=true);
  try {
    await api('outputs/control','POST',{id,action,enabled});
  } catch (error) {
    notify(error.message,true);
  } finally {
    outputOperations.delete(id);
    await loadState();
  }
}

document.addEventListener('click',event=>{
  const button = event.target.closest('[data-output-action], [data-action="delete-output"]');
  if (!button) return;
  const {outputAction:action='delete',outputId:id=button.dataset.value} = button.dataset;
  const output = outputs().find(item=>item.id===id);
  if (action==='create') openOutputWizard();
  else if (action==='rename') {
    const stream = output || legacyStreams().find(item=>item.id===id);
    if (!stream) return;
    const dialog = showDialog('Stream umbenennen',`<div class="field"><label for="renameOutput">Streamname</label>
      <input id="renameOutput" required maxlength="80" value="${esc(stream.name)}"></div>`,'Speichern',async modal=>{
      const name = modal.querySelector('#renameOutput').value.trim();
      if (!name) throw Error('Bitte einen Streamnamen eingeben.');
      const saved = await api('outputs/rename','POST',{id,name});
      return ()=>promptFFmpegRestart(saved.restartRequired?[saved.cameraId]:[],saved.restartOutputs||[]);
    });
    dialog.querySelector('#renameOutput').select();
  }
  else if (action==='edit') {
    const legacy = legacyStreams().find(item=>item.id===id);
    if (output) openOutputWizard(output);
    else if (legacy) openOutputWizard({
      id:legacy.id,name:legacy.name,layout:'full',viewIds:[legacy.id],fps:legacy.fps,
      width:legacy.width-legacy.width%2,height:legacy.height-legacy.height%2,
      go1984Compatibility:!!legacy.go1984Compatibility,paused:!!legacy.paused
    });
  }
  else if (action==='delete') {
    askConfirm(`Ausgabestream „${output.name}“ löschen? Die Ansichten bleiben gespeichert.`,async()=>{
      await api('outputs','DELETE',{id});
    });
  } else changeOutput(id,action);
});

document.addEventListener('change',event=>{
  const id = event.target.dataset.outputToggle;
  if (id) changeOutput(id,'enable',event.target.checked);
});
